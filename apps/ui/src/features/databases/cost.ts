import { hoursPerMonth, rate } from "@/lib/aws-cost";
import { awsPricedRegions, awsPrices, awsPricesGeneratedOn } from "@/lib/aws-prices";
import type { AwsPricedRegion } from "@/lib/aws-prices";
import type { DatabaseAccessChoice } from "./types";

/** The zones a public load balancer spans, each with a public IPv4 address. */
const publicIpZones = 2;

export type CostLineId = "disks" | "loadBalancer" | "publicIps" | "backups";

export type CostLine = {
  id: CostLineId;
  label: string;
  /** The quantity, and the price when there is one. */
  detail: string;
  /** Dollars a month. Null when the line is not priced or not counted in the total. */
  monthly: number | null;
};

export type DatabaseCostEstimate = {
  lines: CostLine[];
  /** Null when no price list covers the region. */
  total: number | null;
  priced: boolean;
  /** Why the lines carry no prices. Present only when `priced` is false. */
  gap?: string;
  /** The day the price file was generated. */
  pricesFrom: string;
};

export type DatabaseCostInput = {
  members: number;
  storageGb: number;
  access: DatabaseAccessChoice;
  /** The AWS region of the environment. Undefined or empty when it is not known. */
  region: string | undefined;
};

function pricedRegion(region: string | undefined): AwsPricedRegion | undefined {
  return awsPricedRegions.find((candidate) => candidate === region);
}

function gapFor(region: string | undefined): string {
  return region
    ? `PDS has no AWS price list for ${region}, so the rows show quantities without prices.`
    : "PDS does not know which AWS region this environment runs in, so the rows show quantities without prices.";
}

/**
 * What a new database adds to the AWS bill each month: a gp3 disk for every
 * member, one load balancer, and the public IPv4 addresses of a public one.
 * Backups are named with their price per GB but stay out of the total, because
 * they grow with the data. Nodes are not here: the environment already pays
 * for them. A region with no price list keeps the quantities and drops the
 * prices.
 */
export function estimateDatabaseCost(input: DatabaseCostInput): DatabaseCostEstimate {
  const { members, storageGb, access } = input;
  const region = pricedRegion(input.region);
  const prices = region ? awsPrices[region] : undefined;
  const isPublic = access === "public";

  const lines: CostLine[] = [
    {
      id: "disks",
      label: "Member disks",
      detail: prices
        ? `${members} × ${storageGb} GB at ${rate(prices.gp3GbMonth)} per GB a month`
        : `${members} × ${storageGb} GB`,
      monthly: prices ? members * storageGb * prices.gp3GbMonth : null,
    },
    {
      id: "loadBalancer",
      label: "Load balancer",
      detail: prices ? `1 × ${rate(prices.loadBalancerHour)} an hour` : "1 load balancer",
      monthly: prices ? prices.loadBalancerHour * hoursPerMonth : null,
    },
  ];

  if (isPublic) {
    lines.push({
      id: "publicIps",
      label: "Public IPv4 addresses",
      detail: prices
        ? `${publicIpZones} × ${rate(prices.publicIpv4Hour)} an hour, one for each zone`
        : `${publicIpZones} addresses, one for each zone`,
      monthly: prices ? prices.publicIpv4Hour * publicIpZones * hoursPerMonth : null,
    });
  }

  lines.push({
    id: "backups",
    label: "Backups in S3",
    detail: prices
      ? `${rate(prices.s3StandardGbMonth)} per GB a month, and they grow with your data`
      : "They grow with your data",
    monthly: null,
  });

  const priced = prices !== undefined;

  return {
    lines,
    total: priced ? lines.reduce((sum, line) => sum + (line.monthly ?? 0), 0) : null,
    priced,
    gap: priced ? undefined : gapFor(input.region),
    pricesFrom: awsPricesGeneratedOn,
  };
}
