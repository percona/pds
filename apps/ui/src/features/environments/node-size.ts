import type { Environment } from "./types";

/** The node group every managed environment was built with before a size could be chosen. */
const defaultNodeType = "m6i.xlarge";
const defaultNodeCount = 3;

/** The size fields of a managed environment's answer. A connected environment has neither. */
export type NodeSize = Pick<Environment, "nodeType" | "nodeCount">;

/** The node group a managed environment holds in AWS, such as "3 x m6i.xlarge". */
export function nodeGroupLabel({ nodeType, nodeCount }: NodeSize): string {
  return `${nodeCount ?? defaultNodeCount} x ${nodeType ?? defaultNodeType}`;
}
