import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { ApiError } from "@/lib/api";
import { deleteSixta, postSixta, putSixtaToken } from "../api";
import type { ConnectionsStatus, SixtaAction, SixtaStatus } from "../types";
import { connectionsKey } from "./use-connections";

/** Every Sixta write answers with the new state, so the card moves without a second read. */
function useKeepSixta() {
  const queryClient = useQueryClient();

  return (sixta: SixtaStatus) =>
    queryClient.setQueryData<ConnectionsStatus>(connectionsKey, (current) =>
      current ? { ...current, sixta } : current,
    );
}

export function useSixtaAction() {
  const keep = useKeepSixta();

  return useMutation<SixtaStatus, ApiError, SixtaAction>({
    mutationFn: (action) => postSixta(action),
    onSuccess: keep,
  });
}

export function useSaveSixtaToken() {
  const keep = useKeepSixta();

  return useMutation<SixtaStatus, ApiError, string>({
    mutationFn: (token) => putSixtaToken(token),
    onSuccess: keep,
  });
}

export function useDisconnectSixta() {
  const keep = useKeepSixta();

  return useMutation<SixtaStatus, ApiError, void>({
    mutationFn: () => deleteSixta(),
    onSuccess: keep,
  });
}
