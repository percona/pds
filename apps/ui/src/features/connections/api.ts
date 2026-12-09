import { requestJson } from "@/lib/api";
import type {
  AssistantInput,
  ConnectionKind,
  ConnectionsStatus,
  CursorInput,
  ServiceNowInput,
  SixtaAction,
  SixtaAllowance,
  SixtaStatus,
} from "./types";

export async function fetchConnections(signal?: AbortSignal): Promise<ConnectionsStatus> {
  const payload = await requestJson<Partial<ConnectionsStatus>>("/api/connections", { signal });

  return {
    servicenow: { configured: payload.servicenow?.configured === true },
    assistant: { configured: payload.assistant?.configured === true },
    cursor: { configured: payload.cursor?.configured === true },
    sixta: readSixta(payload.sixta),
  };
}

const sixtaModes = new Set(["partner", "paste"]);
const sixtaStates = new Set(["not_connected", "enabled", "paused", "disabled"]);

/** readSixta keeps a Sixta state the card can render, and drops anything else. */
export function readSixta(raw: unknown): SixtaStatus | undefined {
  const value = raw as Partial<SixtaStatus> | null | undefined;
  if (!value || !sixtaModes.has(String(value.mode)) || !sixtaStates.has(String(value.state))) {
    return undefined;
  }
  const allowance = value.allowance as Partial<SixtaAllowance> | undefined;

  return {
    mode: value.mode!,
    state: value.state!,
    source: value.source,
    enabledBy: value.enabledBy,
    enabledAt: value.enabledAt,
    allowance:
      typeof allowance?.used === "number" && typeof allowance.limit === "number"
        ? {
            used: allowance.used,
            limit: allowance.limit,
            resetsAt: allowance.resetsAt,
            synthesis: allowance.synthesis === true,
            talkToSixtaUrl: allowance.talkToSixtaUrl,
          }
        : undefined,
  };
}

export function putServiceNow(input: ServiceNowInput, signal?: AbortSignal): Promise<void> {
  return requestJson<void>("/api/connections/servicenow", {
    method: "PUT",
    body: input,
    signal,
  });
}

export function putAssistant(input: AssistantInput, signal?: AbortSignal): Promise<void> {
  return requestJson<void>("/api/connections/assistant", {
    method: "PUT",
    body: input,
    signal,
  });
}

export function putCursor(input: CursorInput, signal?: AbortSignal): Promise<void> {
  return requestJson<void>("/api/connections/cursor", {
    method: "PUT",
    body: input,
    signal,
  });
}

export function deleteConnection(kind: ConnectionKind, signal?: AbortSignal): Promise<void> {
  return requestJson<void>(`/api/connections/${kind}`, {
    method: "DELETE",
    signal,
  });
}

export function postSixta(action: SixtaAction, signal?: AbortSignal): Promise<SixtaStatus> {
  return requestJson<SixtaStatus>(`/api/connections/sixta/${action}`, {
    method: "POST",
    signal,
  }).then((state) => readSixta(state)!);
}

export function putSixtaToken(token: string, signal?: AbortSignal): Promise<SixtaStatus> {
  return requestJson<SixtaStatus>("/api/connections/sixta/token", {
    method: "PUT",
    body: { token },
    signal,
  }).then((state) => readSixta(state)!);
}

export function deleteSixta(signal?: AbortSignal): Promise<SixtaStatus> {
  return requestJson<SixtaStatus>("/api/connections/sixta", {
    method: "DELETE",
    signal,
  }).then((state) => readSixta(state)!);
}
