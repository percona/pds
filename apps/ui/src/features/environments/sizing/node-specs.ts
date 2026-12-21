import type { AwsNodeType } from "@/lib/aws-prices";

/** One node's room for pods, as the scheduler sees it. */
export type NodeRoom = {
  cpuMillis: number;
  memoryMiB: number;
};

export type NodeSpec = {
  vcpu: number;
  memoryGiB: number;
  /** The pods EKS lets the node run, from its network interfaces and their addresses. */
  maxPods: number;
};

export const nodeSpecs: Record<AwsNodeType, NodeSpec> = {
  "m6i.large": { vcpu: 2, memoryGiB: 8, maxPods: 29 },
  "m6i.xlarge": { vcpu: 4, memoryGiB: 16, maxPods: 58 },
  "m6i.2xlarge": { vcpu: 8, memoryGiB: 32, maxPods: 58 },
  "t3.xlarge": { vcpu: 4, memoryGiB: 16, maxPods: 58 },
  "t3.2xlarge": { vcpu: 8, memoryGiB: 32, maxPods: 58 },
  "m7i-flex.xlarge": { vcpu: 4, memoryGiB: 16, maxPods: 58 },
  "m7i-flex.2xlarge": { vcpu: 8, memoryGiB: 32, maxPods: 58 },
  "r7i.xlarge": { vcpu: 4, memoryGiB: 32, maxPods: 58 },
};

/** The text of a node size choice. */
export function nodeTypeLabel(type: AwsNodeType): string {
  const spec = nodeSpecs[type];

  return `${type}: ${spec.vcpu} vCPU, ${spec.memoryGiB} GiB`;
}

/**
 * The share of a node's nominal memory the kernel sees. Chosen so a t3.2xlarge
 * lands on the 30,729 MiB measured on a real node; every type uses the same share.
 */
const kernelVisibleShare = 0.968;
const kubeletReservedBaseMiB = 255;
const kubeletReservedPerPodMiB = 11;
const evictionThresholdMiB = 100;

/** The millicores EKS holds back for each core, by the core's position on the node. */
const cpuHeldBackPerCore = [
  { upToCore: 1, millis: 60 },
  { upToCore: 2, millis: 10 },
  { upToCore: 4, millis: 5 },
  { upToCore: Infinity, millis: 2.5 },
];

function cpuHeldBack(vcpu: number): number {
  let from = 0;
  let held = 0;
  for (const tier of cpuHeldBackPerCore) {
    held += Math.max(Math.min(vcpu, tier.upToCore) - from, 0) * tier.millis;
    from = tier.upToCore;
  }

  return held;
}

/**
 * What a node can schedule: EKS holds back a share of the cores and an amount
 * of memory that grows with the node's pod limit. Only a t3.2xlarge was read
 * from a real node; every other type comes from this formula.
 */
export function nodeAllocatable(type: AwsNodeType): NodeRoom {
  const spec = nodeSpecs[type];
  const heldBackMemory =
    kubeletReservedBaseMiB + kubeletReservedPerPodMiB * spec.maxPods + evictionThresholdMiB;

  return {
    cpuMillis: Math.round(spec.vcpu * 1000 - cpuHeldBack(spec.vcpu)),
    memoryMiB: Math.floor(spec.memoryGiB * 1024 * kernelVisibleShare - heldBackMemory),
  };
}
