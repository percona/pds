import type { Environment } from "./types";

/**
 * Where an environment runs: the region a managed environment was built in, or
 * else the first region its nodes report. Undefined when nothing says.
 */
export function environmentRegion(environment: Environment | undefined): string | undefined {
  if (!environment) {
    return undefined;
  }

  return (
    environment.region ||
    environment.capacity?.nodes.find((node) => node.region)?.region ||
    undefined
  );
}
