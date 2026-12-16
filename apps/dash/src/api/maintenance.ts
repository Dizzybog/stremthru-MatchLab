import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { api } from "@/lib/api";

export type MaintenanceStatus = {
  ends_at: string;
  is_active: boolean;
};

export type NonVideoPurgeStatus = {
  checked: number;
  daily: boolean;
  error?: string;
  id?: string;
  no_video: number;
  status: "done" | "failed" | "idle" | "interrupted" | "started";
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

export function useNonVideoPurgeMutation() {
  const queryClient = useQueryClient();
  const onSuccess = async () => {
    await queryClient.invalidateQueries({
      queryKey: ["/maintenance/purge-non-video"],
    });
  };

  const start = useMutation({
    mutationFn: async () => {
      const { data } = await api<NonVideoPurgeStatus>(
        "POST /maintenance/purge-non-video",
      );
      return data;
    },
    onSuccess,
  });

  const setDaily = useMutation({
    mutationFn: async (daily: boolean) => {
      const { data } = await api<NonVideoPurgeStatus>(
        "PATCH /maintenance/purge-non-video",
        { body: { daily } },
      );
      return data;
    },
    onSuccess,
  });

  return { setDaily, start };
}

export function useNonVideoPurgeStatus() {
  return useQuery({
    queryFn: async () => {
      const { data } = await api<NonVideoPurgeStatus>(
        "/maintenance/purge-non-video",
      );
      return data;
    },
    queryKey: ["/maintenance/purge-non-video"],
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
