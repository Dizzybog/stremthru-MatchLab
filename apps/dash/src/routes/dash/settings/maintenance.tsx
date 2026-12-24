import { createFileRoute } from "@tanstack/react-router";
import { DateTime } from "luxon";
import { useEffect, useState } from "react";
import { toast } from "sonner";

import {
  type TorrentPurgeOptions,
  useMaintenanceMutation,
  useMaintenanceStatus,
  useTorrentPurgeMutation,
  useTorrentPurgeStatus,
} from "@/api/maintenance";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Separator } from "@/components/ui/separator";
import { Switch } from "@/components/ui/switch";
import { extractErrorMessages } from "@/lib/api";

export const Route = createFileRoute("/dash/settings/maintenance")({
  component: RouteComponent,
  staticData: {
    crumb: "Maintenance",
  },
});

// The texts mirror the rules in internal/torrent_info/purge.go. Filters marked
// danger are shown apart, in the Danger Zone.
const purgeFilters: {
  danger?: boolean;
  description: string;
  key: keyof TorrentPurgeOptions;
  label: string;
}[] = [
  {
    description:
      "Torrents that have files in torrent_stream but no video file. Torrents without rows in torrent_stream, and torrents whose known files are less than 90% of their size, are kept.",
    key: "non_video",
    label: "No video",
  },
  {
    description:
      "Torrents smaller than 15 MB. Torrents of unknown size are kept.",
    key: "too_small",
    label: "Smaller than 15 MB",
  },
  {
    danger: true,
    description:
      "Torrents with no IMDb or anime match (in imdb_torrent, anidb_torrent or on any file in torrent_stream) whose title gives no quality, season or episode. Torrents whose title has not been parsed yet, and torrents MatchLab, or the built-in IMDb mapper without MatchLab, has not tried yet, are kept.",
    key: "no_match",
    label: "No match and no quality, season or episode",
  },
];

function PurgeFilterSwitch({
  description,
  disabled,
  id,
  label,
  onCheckedChange,
  value,
}: {
  description: string;
  disabled: boolean;
  id: string;
  label: string;
  onCheckedChange: (checked: boolean) => void;
  value: boolean;
}) {
  return (
    <div className="flex items-start gap-3">
      <Switch
        checked={value}
        disabled={disabled}
        id={id}
        onCheckedChange={onCheckedChange}
      />
      <div className="flex flex-col gap-1">
        <Label htmlFor={id}>{label}</Label>
        <p className="text-muted-foreground text-sm">{description}</p>
      </div>
    </div>
  );
}

function RouteComponent() {
  const status = useMaintenanceStatus();
  const { activate, deactivate } = useMaintenanceMutation();
  const [duration, setDuration] = useState("60s");
  const [timeLeft, setTimeLeft] = useState("");

  useEffect(() => {
    if (!status.data?.is_active || !status.data.ends_at) {
      setTimeLeft("");
      return;
    }

    const endsAt = DateTime.fromISO(status.data.ends_at);

    const update = () => {
      const diff = endsAt.diffNow(["minutes", "seconds"]);
      if (diff.toMillis() <= 0) {
        setTimeLeft("Expired");
        return;
      }
      const mins = Math.floor(diff.minutes);
      const secs = Math.floor(diff.seconds);
      setTimeLeft(mins > 0 ? `${mins}m ${secs}s` : `${secs}s`);
    };

    update();
    const interval = setInterval(update, 1000);
    return () => clearInterval(interval);
  }, [status.data?.is_active, status.data?.ends_at]);

  const handleActivate = () => {
    toast.promise(activate.mutateAsync(duration ? { duration } : undefined), {
      error(err: unknown) {
        return extractErrorMessages(err).join(", ") || "Failed to activate";
      },
      loading: "Activating maintenance...",
      success: "Maintenance activated!",
    });
  };

  const handleDeactivate = () => {
    toast.promise(deactivate.mutateAsync(), {
      error(err: unknown) {
        return extractErrorMessages(err).join(", ") || "Failed to deactivate";
      },
      loading: "Deactivating maintenance...",
      success: "Maintenance deactivated!",
    });
  };

  if (status.isLoading) {
    return <div className="text-muted-foreground text-sm">Loading...</div>;
  }

  const isActive = status.data?.is_active ?? false;

  return (
    <div className="flex flex-col gap-6">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">Maintenance</h2>
        <Badge variant={isActive ? "destructive" : "secondary"}>
          {isActive ? "Active" : "Inactive"}
        </Badge>
      </div>

      {isActive && (
        <div className="flex flex-col gap-4">
          <div className="text-muted-foreground text-sm">
            Maintenance mode is active.
            {timeLeft && (
              <span>
                {" "}
                Time remaining: <strong>{timeLeft}</strong>
              </span>
            )}
          </div>
          <div>
            <Button
              disabled={deactivate.isPending}
              onClick={handleDeactivate}
              variant="destructive"
            >
              Deactivate Maintenance
            </Button>
          </div>
        </div>
      )}

      <div className="flex flex-col gap-4">
        <div className="flex items-end gap-3">
          <div className="flex flex-col gap-2">
            <Label htmlFor="duration">Duration</Label>
            <Input
              id="duration"
              onChange={(e) => setDuration(e.target.value)}
              placeholder="e.g., 30s"
              value={duration}
            />
          </div>
          <Button disabled={activate.isPending} onClick={handleActivate}>
            {isActive ? "Extend Maintenance" : "Activate Maintenance"}
          </Button>
        </div>
        <p className="text-muted-foreground text-sm">
          Activates maintenance mode. Defaults to 60s if no duration is
          specified.
        </p>
      </div>

      <Separator />

      <TorrentPurgeSection />
    </div>
  );
}

// Filters and the daily switch are saved on the server as soon as they change;
// both manual and daily runs use what is saved.
function TorrentPurgeSection() {
  const status = useTorrentPurgeStatus();
  const { start, update } = useTorrentPurgeMutation();
  const data = status.data;
  const isRunning = data?.status === "started";
  const options = data?.options;
  const nothingSelected =
    !options || !(options.non_video || options.too_small || options.no_match);

  const save = (
    body: { daily: boolean } | { options: TorrentPurgeOptions },
  ) => {
    toast.promise(update.mutateAsync(body), {
      error(err: unknown) {
        return extractErrorMessages(err).join(", ") || "Failed to save";
      },
      loading: "Saving...",
      success: "Saved",
    });
  };

  const handleStart = () => {
    toast.promise(start.mutateAsync(), {
      error(err: unknown) {
        return extractErrorMessages(err).join(", ") || "Failed to start";
      },
      loading: "Starting torrent purge...",
      success: "Torrent purge started!",
    });
  };

  const renderFilter = (filter: (typeof purgeFilters)[number]) => (
    <PurgeFilterSwitch
      description={filter.description}
      disabled={!options || update.isPending || isRunning}
      id={`torrent-purge-${filter.key}`}
      key={filter.key}
      label={filter.label}
      onCheckedChange={(checked) =>
        options && save({ options: { ...options, [filter.key]: checked } })
      }
      value={options?.[filter.key] ?? false}
    />
  );

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">Torrent Purge</h2>
        {data && data.status !== "idle" && (
          <Badge
            variant={
              data.status === "failed" || data.status === "interrupted"
                ? "destructive"
                : "secondary"
            }
          >
            {data.status === "started" ? "Running" : data.status}
          </Badge>
        )}
      </div>
      <p className="text-muted-foreground text-sm">
        Removes the torrents the selected filters match from torrent_info,
        torrent_stream, imdb_torrent and anidb_torrent. It runs in the
        background in small batches. The daily run uses the same filters, and
        checks only torrents added or changed since the last run; a manual run,
        or the first run after the filters change, checks every torrent.
      </p>

      {data && data.status !== "idle" && (
        <div className="text-muted-foreground text-sm">
          {data.trigger === "daily" ? "Daily run" : "Manual run"}
          {data.updated_at &&
            `, ${DateTime.fromISO(data.updated_at).toLocaleString(DateTime.DATETIME_MED)}`}
          : checked <strong>{data.checked}</strong>
          {data.since && (
            <>
              {" "}
              changed since{" "}
              {DateTime.fromISO(data.since).toLocaleString(
                DateTime.DATETIME_MED,
              )}
            </>
          )}
          , removed <strong>{data.no_video}</strong> without video,{" "}
          <strong>{data.too_small}</strong> under 15 MB and{" "}
          <strong>{data.no_match}</strong> without a match.
          {data.error && (
            <div className="text-destructive mt-1">{data.error}</div>
          )}
        </div>
      )}

      <div className="flex flex-col gap-4">
        {purgeFilters.filter((f) => !f.danger).map(renderFilter)}
      </div>

      <div className="border-destructive/50 flex flex-col gap-4 rounded-md border p-4">
        <h3 className="text-destructive font-semibold">Danger Zone</h3>
        {purgeFilters.filter((f) => f.danger).map(renderFilter)}
      </div>

      <div className="flex flex-wrap items-center gap-6">
        <AlertDialog>
          <AlertDialogTrigger asChild>
            <Button
              disabled={isRunning || start.isPending || nothingSelected}
              variant="destructive"
            >
              {isRunning ? "Purge Running..." : "Purge"}
            </Button>
          </AlertDialogTrigger>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>Purge torrents?</AlertDialogTitle>
              <AlertDialogDescription>
                Removes{" "}
                {purgeFilters
                  .filter((f) => options?.[f.key])
                  .map((f) => f.label.toLowerCase())
                  .join(", ")}{" "}
                torrents. Removed torrents are deleted from the database. They
                come back only if an indexer, DHT or a debrid store reports them
                again.
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              <AlertDialogAction onClick={handleStart}>Purge</AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        <div className="flex items-center gap-2">
          <Switch
            checked={data?.daily ?? false}
            disabled={!data || update.isPending}
            id="torrent-purge-daily"
            onCheckedChange={(daily) => save({ daily })}
          />
          <Label htmlFor="torrent-purge-daily">Daily purge</Label>
        </div>
      </div>
    </div>
  );
}
