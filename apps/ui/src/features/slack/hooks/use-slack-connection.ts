import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import type { ApiError } from "@/lib/api";
import {
  deleteSlackConnection,
  deleteSlackMapping,
  fetchSlackChannels,
  fetchSlackConnection,
  fetchSlackMappings,
  putSlackMapping,
  startSlackInstall,
  type MapTeamInput,
} from "../api";
import type { SlackChannel, SlackConnectionStatus, SlackMappings } from "../types";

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

export const slackMappingsKey = ["slack-mappings"] as const;

export function useSlackMappings() {
  return useQuery<SlackMappings, ApiError>({
    queryKey: slackMappingsKey,
    queryFn: ({ signal }) => fetchSlackMappings(signal),
  });
}

/** The channels the app was invited to. Read when the picker opens. */
export function useSlackChannels(enabled: boolean) {
  return useQuery<SlackChannel[], ApiError>({
    queryKey: ["slack-channels"],
    queryFn: ({ signal }) => fetchSlackChannels(signal),
    enabled,
    staleTime: 0,
  });
}

export function useMapTeam() {
  const queryClient = useQueryClient();

  return useMutation<void, ApiError, MapTeamInput>({
    mutationFn: putSlackMapping,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: slackMappingsKey }),
  });
}

export function useUnmapTeam() {
  const queryClient = useQueryClient();

  return useMutation<void, ApiError, number>({
    mutationFn: deleteSlackMapping,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: slackMappingsKey }),
  });
}
