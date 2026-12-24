import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api } from "@/lib/api";

export type MaintenanceStatus = {
  ends_at: string;
  is_active: boolean;
};

export type TorrentPurgeOptions = {
  no_match: boolean;
  non_video: boolean;
  too_small: boolean;
};

// The counts are of the latest run. since is set when that run checked only
// torrents changed after it.
export type TorrentPurgeStatus = {
  checked: number;
  daily: boolean;
  error?: string;
  id?: string;
  no_match: number;
  no_video: number;
  options: TorrentPurgeOptions;
  since?: string;
  status: "done" | "failed" | "idle" | "interrupted" | "started";
  too_small: number;
  trigger?: "daily" | "manual";
  updated_at?: string;
};

export function useMaintenanceMutation() {
  const queryClient = useQueryClient();

  const activate = useMutation({
    mutationFn: activateMaintenance,
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["/maintenance"] });
    },
  });

  const deactivate = useMutation({
    mutationFn: deactivateMaintenance,
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["/maintenance"] });
    },
  });

  return { activate, deactivate };
}

export function useMaintenanceStatus() {
  return useQuery({
    queryFn: getMaintenanceStatus,
    queryKey: ["/maintenance"],
    refetchInterval: 10_000,
    staleTime: 10_000,
  });
}

export function useTorrentPurgeMutation() {
  const queryClient = useQueryClient();
  const onSuccess = async () => {
    await queryClient.invalidateQueries({
      queryKey: ["/maintenance/purge-torrents"],
    });
  };

  const start = useMutation({
    mutationFn: async () => {
      const { data } = await api<TorrentPurgeStatus>(
        "POST /maintenance/purge-torrents",
      );
      return data;
    },
    onSuccess,
  });

  const update = useMutation({
    mutationFn: async (
      body: { daily: boolean } | { options: TorrentPurgeOptions },
    ) => {
      const { data } = await api<TorrentPurgeStatus>(
        "PATCH /maintenance/purge-torrents",
        { body },
      );
      return data;
    },
    onSuccess,
  });

  return { start, update };
}

// Polls only while a purge is running.
export function useTorrentPurgeStatus() {
  return useQuery({
    queryFn: async () => {
      const { data } = await api<TorrentPurgeStatus>(
        "/maintenance/purge-torrents",
      );
      return data;
    },
    queryKey: ["/maintenance/purge-torrents"],
    refetchInterval: (query) =>
      query.state.data?.status === "started" ? 2000 : false,
  });
}

async function activateMaintenance(params?: { duration: string }) {
  const { data } = await api<MaintenanceStatus>("POST /maintenance", {
    body: params ?? {},
  });
  return data;
}

async function deactivateMaintenance() {
  const { data } = await api<MaintenanceStatus>("DELETE /maintenance");
  return data;
}

async function getMaintenanceStatus() {
  const { data } = await api<MaintenanceStatus>("/maintenance");
  return data;
}
