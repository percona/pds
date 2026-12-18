import type { Environment } from "./types";

/** The node group every managed environment was built with before a size could be chosen. */
const defaultNodeType = "m6i.xlarge";
const defaultNodeCount = 3;

/** The size fields of a managed environment's answer. A connected environment has neither. */
export type NodeSize = Pick<Environment, "nodeType" | "nodeCount" | "capacityType">;

/**
 * The node group a managed environment holds in AWS, such as "3 x m6i.xlarge", with
 * "(Spot)" after it when the nodes are Spot instances.
 */
export function nodeGroupLabel({ nodeType, nodeCount, capacityType }: NodeSize): string {
  const group = `${nodeCount ?? defaultNodeCount} x ${nodeType ?? defaultNodeType}`;

  return capacityType === "SPOT" ? `${group} (Spot)` : group;
}
