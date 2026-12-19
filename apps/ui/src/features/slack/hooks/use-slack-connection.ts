import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiError } from "@/lib/api";
import { deleteSlackConnection, fetchSlackConnection, startSlackInstall } from "../api";
import type { SlackConnectionStatus } from "../types";

export const slackConnectionKey = ["slack-connection"] as const;

export function useSlackConnection() {
  return useQuery<SlackConnectionStatus, ApiError>({
    queryKey: slackConnectionKey,
    queryFn: ({ signal }) => fetchSlackConnection(signal),
  });
}

export function useStartSlackInstall() {
  return useMutation<string, ApiError, void>({ mutationFn: () => startSlackInstall() });
}

export function useDisconnectSlack() {
  const queryClient = useQueryClient();

  return useMutation<void, ApiError, void>({
    mutationFn: () => deleteSlackConnection(),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: slackConnectionKey }),
  });
}
