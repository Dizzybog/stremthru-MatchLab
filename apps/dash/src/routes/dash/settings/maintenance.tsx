import { createFileRoute } from "@tanstack/react-router";
import { DateTime } from "luxon";
import { useEffect, useState } from "react";
import { toast } from "sonner";

import {
  useMaintenanceMutation,
  useMaintenanceStatus,
  useNonVideoPurgeMutation,
  useNonVideoPurgeStatus,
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

function NonVideoPurgeSection() {
  const status = useNonVideoPurgeStatus();
  const { setDaily, start } = useNonVideoPurgeMutation();
  const data = status.data;
  const isRunning = data?.status === "started";

  const handleStart = () => {
    toast.promise(start.mutateAsync(), {
      error(err: unknown) {
        return extractErrorMessages(err).join(", ") || "Failed to start";
      },
      loading: "Starting non-video purge...",
      success: "Non-video purge started!",
    });
  };

  const handleDaily = (daily: boolean) => {
    toast.promise(setDaily.mutateAsync(daily), {
      error(err: unknown) {
        return extractErrorMessages(err).join(", ") || "Failed to save";
      },
      loading: "Saving...",
      success: daily ? "Daily non-video purge on" : "Daily non-video purge off",
    });
  };

  return (
    <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <h2 className="text-lg font-semibold">Non-Video Purge</h2>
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
        Removes torrents that have files in torrent_stream but no video file
        from torrent_info, torrent_stream, imdb_torrent and anidb_torrent.
        Torrents without rows in torrent_stream, and torrents whose known files
        are less than 90% of their size, are kept. It runs in the background in
        small batches.
      </p>

      {data && data.status !== "idle" && (
        <div className="text-muted-foreground text-sm">
          {data.trigger === "daily" ? "Daily run" : "Manual run"}
          {data.updated_at &&
            `, ${DateTime.fromISO(data.updated_at).toLocaleString(DateTime.DATETIME_MED)}`}
          : checked <strong>{data.checked}</strong>, removed{" "}
          <strong>{data.no_video}</strong> without video.
          {data.error && (
            <div className="text-destructive mt-1">{data.error}</div>
          )}
        </div>
      )}

      <div className="flex flex-wrap items-center gap-6">
        <AlertDialog>
          <AlertDialogTrigger asChild>
            <Button
              disabled={isRunning || start.isPending}
              variant="destructive"
            >
              {isRunning ? "Purge Running..." : "Purge Non-Video Torrents"}
            </Button>
          </AlertDialogTrigger>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>Purge non-video torrents?</AlertDialogTitle>
              <AlertDialogDescription>
                Removed torrents are deleted from the database. They come back
                only if an indexer, DHT or a debrid store reports them again.
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel>Cancel</AlertDialogCancel>
              <AlertDialogAction onClick={handleStart}>
                Purge Non-Video Torrents
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        <div className="flex items-center gap-2">
          <Switch
            checked={data?.daily ?? false}
            disabled={!data || setDaily.isPending}
            id="non-video-purge-daily"
            onCheckedChange={handleDaily}
          />
          <Label htmlFor="non-video-purge-daily">Daily non-video purge</Label>
        </div>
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

      <NonVideoPurgeSection />
    </div>
  );
}
