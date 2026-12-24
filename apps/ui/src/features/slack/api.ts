import { requestJson } from "@/lib/api";
import type {
  SlackChannel,
  SlackConnectionStatus,
  SlackMappings,
  SlackUnavailableReason,
} from "./types";

const reasons: readonly SlackUnavailableReason[] = ["not_configured", "off"];

export async function fetchSlackConnection(signal?: AbortSignal): Promise<SlackConnectionStatus> {
  const payload = await requestJson<Partial<SlackConnectionStatus>>("/api/slack/connection", {
    signal,
  });
  const reason = reasons.find((known) => known === payload.reason);

  return {
    available: payload.available === true,
    reason,
    connected: payload.connected === true,
    workspaceName: payload.workspaceName,
    installedBy: payload.installedBy,
    installedAt: payload.installedAt,
    broken: payload.broken === true,
  };
}

/** Starts Add to Slack and returns the address on Slack to send the browser to. */
export async function startSlackInstall(signal?: AbortSignal): Promise<string> {
  const payload = await requestJson<{ url?: string }>("/api/slack/install", {
    method: "POST",
    signal,
  });

  return payload.url ?? "";
}

export function deleteSlackConnection(signal?: AbortSignal): Promise<void> {
  return requestJson<void>("/api/slack/connection", { method: "DELETE", signal });
}

export function fetchSlackChannels(signal?: AbortSignal): Promise<SlackChannel[]> {
  return requestJson<SlackChannel[]>("/api/slack/channels", { signal });
}

export function fetchSlackMappings(signal?: AbortSignal): Promise<SlackMappings> {
  return requestJson<SlackMappings>("/api/slack/mappings", { signal });
}

export type MapTeamInput = {
  teamId: number;
  channelId: string;
  events: string[];
  confirmShared: boolean;
};

export function putSlackMapping(input: MapTeamInput): Promise<void> {
  return requestJson<void>(`/api/slack/mappings/${input.teamId}`, {
    method: "PUT",
    body: { channelId: input.channelId, events: input.events, confirmShared: input.confirmShared },
  });
}

export function deleteSlackMapping(teamId: number): Promise<void> {
  return requestJson<void>(`/api/slack/mappings/${teamId}`, { method: "DELETE" });
}
