import { useMutation, useQuery } from "@tanstack/react-query";
import type { ApiError } from "@/lib/api";
import { fetchFeedbackChannel, sendFeedback } from "../api";
import type { FeedbackChannel, SendFeedbackInput } from "../types";

export const feedbackChannelKey = ["feedback", "channel"] as const;

/** Where feedback goes. It changes only with the control plane's configuration. */
export function useFeedbackChannel(enabled = true) {
  return useQuery<FeedbackChannel, ApiError>({
    queryKey: feedbackChannelKey,
    queryFn: ({ signal }) => fetchFeedbackChannel(signal),
    staleTime: Infinity,
    enabled,
  });
}

/** Emails one message to the PDS team. */
export function useSendFeedback() {
  return useMutation<void, ApiError, SendFeedbackInput>({
    mutationFn: (input) => sendFeedback(input),
  });
}
