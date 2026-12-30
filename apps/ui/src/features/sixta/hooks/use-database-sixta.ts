import { useQuery } from "@tanstack/react-query";
import type { ApiError } from "@/lib/api";
import { fetchDatabaseSixta } from "../api";
import type { DatabaseSixta } from "../types";

/** Reads arrive on their own schedule, so the block looks again about once a minute. */
export const sixtaPollMs = 60_000;

export const sixtaKey = (databaseId: string) => ["sixta", databaseId] as const;

/**
 * What Sixta last found on one database. A failed look keeps the last answer,
 * which is how the block keeps its findings when a refresh fails.
 */
export function useDatabaseSixta(databaseId: string, enabled: boolean) {
  return useQuery<DatabaseSixta, ApiError>({
    queryKey: sixtaKey(databaseId),
    queryFn: ({ signal }) => fetchDatabaseSixta(databaseId, signal),
    enabled: enabled && databaseId !== "",
    refetchInterval: sixtaPollMs,
  });
}
