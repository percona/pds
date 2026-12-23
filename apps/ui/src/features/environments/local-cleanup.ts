import { guidePath } from "./guide-path";

/** Where the guide for removing a local environment lives. */
export function localCleanupPath(environment: string, namespace?: string): string {
  return guidePath(environment, "local-cleanup", namespace);
}
