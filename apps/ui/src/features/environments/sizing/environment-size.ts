import type { AwsNodeType } from "@/lib/aws-prices";
import { nodeSpecs } from "./node-specs";

/** The control plane refuses a managed environment outside this range. */
export const minNodeCount = 3;
export const maxNodeCount = 12;

export const nodeCountChoices: readonly number[] = Array.from(
  { length: maxNodeCount - minNodeCount + 1 },
  (_, index) => minNodeCount + index,
);

export type SizeId = "small" | "medium" | "large";

export type SizeOption = {
  id: SizeId;
  label: string;
  nodeType: AwsNodeType;
  nodeCount: number;
};

export const sizeOptions: readonly SizeOption[] = [
  { id: "small", label: "Small", nodeType: "m6i.large", nodeCount: 3 },
  { id: "medium", label: "Medium", nodeType: "m6i.xlarge", nodeCount: 3 },
  { id: "large", label: "Large", nodeType: "m6i.2xlarge", nodeCount: 3 },
];

/** What a create builds when it names no size. */
const defaultSize = { nodeType: "m6i.xlarge", nodeCount: 3 } as const satisfies {
  nodeType: AwsNodeType;
  nodeCount: number;
};

/** The size the page sends: one of the options, or whatever Advanced was set to. */
export type SizeChoice = {
  id: SizeId | "custom";
  nodeType: AwsNodeType;
  nodeCount: number;
};

export function pickSize(id: SizeId): SizeChoice {
  const option = sizeOptions.find((candidate) => candidate.id === id);
  if (!option) {
    throw new Error(`Unknown size ${id}`);
  }

  return { id, nodeType: option.nodeType, nodeCount: option.nodeCount };
}

/** Custom starts from the size in hand, or today's default when none is picked. */
export function customSize(current: SizeChoice | null): SizeChoice {
  const from = current ?? defaultSize;

  return { id: "custom", nodeType: from.nodeType, nodeCount: from.nodeCount };
}

/** Any edit in Advanced makes the size Custom, even one that lands on an option. */
export function editNodeType(current: SizeChoice | null, nodeType: AwsNodeType): SizeChoice {
  return { ...customSize(current), nodeType };
}

export function editNodeCount(current: SizeChoice | null, nodeCount: number): SizeChoice {
  const whole = Math.round(nodeCount);

  return {
    ...customSize(current),
    nodeCount: Math.min(Math.max(whole, minNodeCount), maxNodeCount),
  };
}

/** The On-Demand Standard vCPUs AWS must allow for the size's nodes. */
export function sizeVcpus(size: Pick<SizeChoice, "nodeType" | "nodeCount">): number {
  return size.nodeCount * nodeSpecs[size.nodeType].vcpu;
}
