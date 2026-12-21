import { afterEach, describe, expect, it } from "vitest";
import { awsPrices, awsPricesGeneratedOn } from "@/lib/aws-prices";
import { estimateEnvironmentCost, nodeDiskGb, plannedDiskGb } from "./environment-cost";
import { editNodeCount, editNodeType, pickSize } from "./environment-size";

const region = "us-west-2";

function lines(estimate: ReturnType<typeof estimateEnvironmentCost>) {
  return estimate.lines.map((line) => [line.id, line.detail, line.monthly]);
}

describe("estimateEnvironmentCost", () => {
  it("totals a Small environment in us-west-2 with no databases", () => {
    const estimate = estimateEnvironmentCost({ size: pickSize("small"), region, counts: {} });

    expect(estimate.priced).toBe(true);
    expect(estimate.gap).toBeUndefined();
    expect(estimate.pricesFrom).toBe(awsPricesGeneratedOn);
    expect(lines(estimate)).toEqual([
      ["controlPlane", "1 × $0.10 an hour", expect.closeTo(73, 5)],
      ["nodes", "3 × m6i.large at $0.096 an hour", expect.closeTo(210.24, 5)],
      ["nodeDisks", "3 × 20 GB at $0.08 per GB a month", expect.closeTo(4.8, 5)],
      [
        "nat",
        "1 × $0.045 an hour, plus $0.005 an hour for its public IPv4 address",
        expect.closeTo(36.5, 5),
      ],
    ]);
    expect(estimate.total).toBeCloseTo(324.54, 5);
  });

  it("totals a Medium environment", () => {
    const estimate = estimateEnvironmentCost({ size: pickSize("medium"), region, counts: {} });

    expect(estimate.total).toBeCloseTo(534.78, 5);
  });

  it("totals a Large environment", () => {
    const estimate = estimateEnvironmentCost({ size: pickSize("large"), region, counts: {} });

    expect(estimate.total).toBeCloseTo(955.26, 5);
  });

  it("prices a custom size by its node type and count", () => {
    const estimate = estimateEnvironmentCost({
      size: editNodeCount(editNodeType(pickSize("medium"), "r7i.xlarge"), 5),
      region,
      counts: {},
    });

    const nodes = (awsPrices[region].nodeHour["r7i.xlarge"] ?? 0) * 5 * 730;
    expect(estimate.lines.find((line) => line.id === "nodes")?.monthly).toBeCloseTo(nodes, 5);
    expect(estimate.total).toBeCloseTo(36.5 + 73 + nodes + 5 * nodeDiskGb * 0.08, 5);
  });

  describe("with Spot nodes", () => {
    it("keeps the on-demand numbers as the ceiling and names the rate the nodes are priced at", () => {
      const onDemand = estimateEnvironmentCost({ size: pickSize("medium"), region, counts: {} });
      const spot = estimateEnvironmentCost({
        size: pickSize("medium"),
        region,
        counts: {},
        capacityType: "SPOT",
      });

      expect(spot.total).toBe(onDemand.total);
      expect(spot.lines.map((line) => line.monthly)).toEqual(
        onDemand.lines.map((line) => line.monthly),
      );
      expect(spot.lines.find((line) => line.id === "nodes")?.detail).toBe(
        "3 × m6i.xlarge at the on-demand rate of $0.192 an hour",
      );
      expect(spot.spotNote).toBe(
        "Nodes are priced at on-demand rates. Spot nodes usually cost well below that, so treat this total as a ceiling.",
      );
    });

    it("says nothing about Spot for on-demand nodes", () => {
      for (const capacityType of [undefined, "ON_DEMAND" as const]) {
        const estimate = estimateEnvironmentCost({
          size: pickSize("medium"),
          region,
          counts: {},
          capacityType,
        });

        expect(estimate.spotNote).toBeUndefined();
        expect(estimate.lines.find((line) => line.id === "nodes")?.detail).toBe(
          "3 × m6i.xlarge at $0.192 an hour",
        );
      }
    });

    it("gives no note where there are no prices to describe", () => {
      const estimate = estimateEnvironmentCost({
        size: pickSize("medium"),
        region: "ap-south-1",
        counts: {},
        capacityType: "SPOT",
      });

      expect(estimate.priced).toBe(false);
      expect(estimate.spotNote).toBeUndefined();
      expect(estimate.lines.find((line) => line.id === "nodes")?.detail).toBe("3 × m6i.xlarge");
    });
  });

  it("adds the disks of the databases planned, each member at its profile's storage", () => {
    const counts = { staging: { mysql: 1, postgresql: 1 }, dev: { mysql: 2 } };
    const estimate = estimateEnvironmentCost({ size: pickSize("medium"), region, counts });

    // Two Staging databases of 3 x 100 GB and two Dev databases of 1 x 20 GB.
    expect(plannedDiskGb(counts)).toBe(640);
    expect(estimate.lines.at(-1)).toMatchObject({
      id: "plannedDisks",
      label: "Planned database disks",
      detail: "640 GB at $0.08 per GB a month",
    });
    expect(estimate.lines.at(-1)?.monthly).toBeCloseTo(51.2, 5);
    expect(estimate.total).toBeCloseTo(534.78 + 51.2, 5);
  });

  it("leaves the planned databases' row out when none is planned", () => {
    const estimate = estimateEnvironmentCost({
      size: pickSize("medium"),
      region,
      counts: { prod: { mysql: 0 } },
    });

    expect(estimate.lines.map((line) => line.id)).not.toContain("plannedDisks");
  });

  it("follows the region", () => {
    const west = estimateEnvironmentCost({ size: pickSize("medium"), region, counts: {} });
    const saoPaulo = estimateEnvironmentCost({
      size: pickSize("medium"),
      region: "sa-east-1",
      counts: {},
    });

    const prices = awsPrices["sa-east-1"];
    const expected =
      (prices.eksControlPlaneHour +
        prices.natGatewayHour +
        prices.publicIpv4Hour +
        3 * (prices.nodeHour["m6i.xlarge"] ?? 0)) *
        730 +
      3 * nodeDiskGb * prices.gp3GbMonth;
    expect(saoPaulo.total).toBeCloseTo(expected, 5);
    expect(saoPaulo.total).not.toBeCloseTo(west.total ?? 0, 0);
  });

  it("shows quantities without prices or a total for a region with no price list", () => {
    const estimate = estimateEnvironmentCost({
      size: pickSize("medium"),
      region: "ap-south-1",
      counts: { dev: { mysql: 1 } },
    });

    expect(estimate.priced).toBe(false);
    expect(estimate.total).toBeNull();
    expect(estimate.gap).toBe(
      "Prices for ap-south-1 are not available yet, so the rows show quantities without prices.",
    );
    expect(lines(estimate)).toEqual([
      ["controlPlane", "1 EKS control plane", null],
      ["nodes", "3 × m6i.xlarge", null],
      ["nodeDisks", "3 × 20 GB", null],
      ["nat", "1 NAT gateway and its public IPv4 address", null],
      ["plannedDisks", "20 GB", null],
    ]);
  });

  it("asks for a region when there is none", () => {
    const estimate = estimateEnvironmentCost({ size: pickSize("medium"), region: "", counts: {} });

    expect(estimate.total).toBeNull();
    expect(estimate.gap).toBe("Choose a region to see prices.");
  });

  describe("when the price file lacks the node type in a covered region", () => {
    const prices = awsPrices[region].nodeHour;
    const kept = prices["m6i.xlarge"];

    afterEach(() => {
      prices["m6i.xlarge"] = kept;
    });

    it("gives no total and names the node type", () => {
      delete prices["m6i.xlarge"];

      const estimate = estimateEnvironmentCost({ size: pickSize("medium"), region, counts: {} });

      expect(estimate.priced).toBe(false);
      expect(estimate.total).toBeNull();
      expect(estimate.gap).toBe(
        "Prices for m6i.xlarge in us-west-2 are not available yet, so the rows show quantities without prices.",
      );
    });
  });
});
