import { engines } from "@/features/databases";
import { profiles } from "@/features/profiles";
import { hoursPerMonth, pricedRegion, rate } from "@/lib/aws-cost";
import { awsPrices, awsPricesGeneratedOn } from "@/lib/aws-prices";
import type { CapacityType } from "../types";
import type { Counts } from "./fit";
import type { SizeChoice } from "./environment-size";

/**
 * The root volume of each node. The template sets no disk size, so EKS gives
 * every node its default of 20 GB of gp3.
 */
export const nodeDiskGb = 20;

/** The price file holds on-demand prices only, and a Spot node costs no more than one. */
const spotNote =
  "Nodes are priced at on-demand rates. Spot nodes usually cost well below that, so treat this total as a ceiling.";

export type EnvironmentCostLineId = "controlPlane" | "nodes" | "nodeDisks" | "nat" | "plannedDisks";

export type EnvironmentCostLine = {
  id: EnvironmentCostLineId;
  label: string;
  /** The quantity, and the price when there is one. */
  detail: string;
  /** Dollars a month. Null when the region is not priced. */
  monthly: number | null;
};

export type EnvironmentCostEstimate = {
  lines: EnvironmentCostLine[];
  /** Null when the price file cannot price the environment. */
  total: number | null;
  priced: boolean;
  /** Why the lines carry no prices. Present only when `priced` is false. */
  gap?: string;
  /** Says that Spot nodes are priced at on-demand rates. Present only for priced Spot nodes. */
  spotNote?: string;
  /** The day the price file was generated. */
  pricesFrom: string;
};

export type EnvironmentCostInput = {
  size: Pick<SizeChoice, "nodeType" | "nodeCount">;
  /** The AWS region the environment is built in. */
  region: string;
  /** The databases the plan holds. */
  counts: Counts;
  /** Spot nodes are priced at the on-demand rate. */
  capacityType?: CapacityType;
};

/** The GB of gp3 the planned databases' members add: every member has its own disk. */
export function plannedDiskGb(counts: Counts): number {
  let gb = 0;
  for (const profile of profiles) {
    for (const engine of engines) {
      gb += (counts[profile.id]?.[engine.id] ?? 0) * profile.members * profile.storageGb;
    }
  }

  return gb;
}

/**
 * What a managed environment costs AWS each month at list prices: the EKS
 * control plane, the nodes and their disks, the NAT gateway and its public
 * address, and the disks of the databases planned. Backups, traffic and load
 * balancers are left out because they depend on use. A region or node type
 * the price file does not cover keeps the quantities and drops the prices and
 * the total. Spot nodes keep the on-demand numbers: the price file holds no Spot
 * prices, and Spot is usually well below them.
 */
export function estimateEnvironmentCost(input: EnvironmentCostInput): EnvironmentCostEstimate {
  const { size, counts } = input;
  const region = pricedRegion(input.region);
  const prices = region ? awsPrices[region] : undefined;
  const nodeHour = prices?.nodeHour[size.nodeType];
  const priced = prices !== undefined && nodeHour !== undefined;
  const plannedGb = plannedDiskGb(counts);
  const spot = input.capacityType === "SPOT";

  const lines: EnvironmentCostLine[] = [
    {
      id: "controlPlane",
      label: "EKS control plane",
      detail: priced ? `1 × ${rate(prices.eksControlPlaneHour)} an hour` : "1 EKS control plane",
      monthly: priced ? prices.eksControlPlaneHour * hoursPerMonth : null,
    },
    {
      id: "nodes",
      label: "Nodes",
      detail: priced
        ? `${size.nodeCount} × ${size.nodeType} at ${spot ? "the on-demand rate of " : ""}${rate(nodeHour)} an hour`
        : `${size.nodeCount} × ${size.nodeType}`,
      monthly: priced ? nodeHour * size.nodeCount * hoursPerMonth : null,
    },
    {
      id: "nodeDisks",
      label: "Node disks",
      detail: priced
        ? `${size.nodeCount} × ${nodeDiskGb} GB at ${rate(prices.gp3GbMonth)} per GB a month`
        : `${size.nodeCount} × ${nodeDiskGb} GB`,
      monthly: priced ? size.nodeCount * nodeDiskGb * prices.gp3GbMonth : null,
    },
    {
      id: "nat",
      label: "NAT gateway and its public IP",
      detail: priced
        ? `1 × ${rate(prices.natGatewayHour)} an hour, plus ${rate(prices.publicIpv4Hour)} an hour for its public IPv4 address`
        : "1 NAT gateway and its public IPv4 address",
      monthly: priced ? (prices.natGatewayHour + prices.publicIpv4Hour) * hoursPerMonth : null,
    },
  ];

  if (plannedGb > 0) {
    lines.push({
      id: "plannedDisks",
      label: "Planned database disks",
      detail: priced
        ? `${plannedGb} GB at ${rate(prices.gp3GbMonth)} per GB a month`
        : `${plannedGb} GB`,
      monthly: priced ? plannedGb * prices.gp3GbMonth : null,
    });
  }

  return {
    lines,
    total: priced ? lines.reduce((sum, line) => sum + (line.monthly ?? 0), 0) : null,
    priced,
    spotNote: priced && spot ? spotNote : undefined,
    gap: priced ? undefined : gapFor(input.region, region, size.nodeType),
    pricesFrom: awsPricesGeneratedOn,
  };
}

function gapFor(region: string, covered: string | undefined, nodeType: string): string {
  if (region === "") {
    return "Choose a region to see prices.";
  }
  const what = covered === undefined ? region : `${nodeType} in ${region}`;

  return `Prices for ${what} are not available yet, so the rows show quantities without prices.`;
}
