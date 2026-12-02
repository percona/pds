import { requestJson } from "@/lib/api";
import type { FeedbackChannel, SendFeedbackInput } from "./types";

export function fetchFeedbackChannel(signal?: AbortSignal): Promise<FeedbackChannel> {
  return requestJson<FeedbackChannel>("/api/feedback", { signal });
}

export function sendFeedback(input: SendFeedbackInput, signal?: AbortSignal): Promise<void> {
  return requestJson<void>("/api/feedback", { method: "POST", body: input, signal });
}
