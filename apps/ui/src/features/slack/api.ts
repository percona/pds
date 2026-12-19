import { requestJson } from "@/lib/api";
import type { SlackConnectionStatus, SlackUnavailableReason } from "./types";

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
