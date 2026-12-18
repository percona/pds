import { describe, expect, it } from "vitest";
import { awsPrices, awsPricesGeneratedOn } from "@/lib/aws-prices";
import { estimateDatabaseCost } from "./cost";

const profiles = {
  dev: { members: 1, storageGb: 20 },
  staging: { members: 3, storageGb: 100 },
  prod: { members: 3, storageGb: 250 },
} as const;

function line(estimate: ReturnType<typeof estimateDatabaseCost>, id: string) {
  const found = estimate.lines.find((item) => item.id === id);
  if (!found) throw new Error(`no ${id} line`);

  return found;
}

describe("estimateDatabaseCost in us-west-2", () => {
  const region = "us-west-2";

  it("prices a Dev database behind a private load balancer", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "private",
      region,
    });

    expect(estimate.priced).toBe(true);
    expect(line(estimate, "disks").monthly).toBeCloseTo(1.6, 2);
    expect(line(estimate, "disks").detail).toBe("1 × 20 GB at $0.08 per GB a month");
    expect(line(estimate, "loadBalancer").monthly).toBeCloseTo(18.25, 2);
    expect(estimate.lines.map((item) => item.id)).toEqual(["disks", "loadBalancer", "backups"]);
    expect(estimate.total).toBeCloseTo(19.85, 2);
  });

  it("prices a Staging database behind a private load balancer", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.staging,
      engine: "mysql",
      access: "private",
      region,
    });

    expect(line(estimate, "disks").monthly).toBeCloseTo(24, 2);
    expect(line(estimate, "disks").detail).toBe("3 × 100 GB at $0.08 per GB a month");
    expect(estimate.total).toBeCloseTo(42.25, 2);
  });

  it("prices a Prod database behind a private load balancer", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.prod,
      engine: "mysql",
      access: "private",
      region,
    });

    expect(line(estimate, "disks").monthly).toBeCloseTo(60, 2);
    expect(estimate.total).toBeCloseTo(78.25, 2);
  });

  it("adds the public addresses of a public load balancer for each profile", () => {
    const totals = Object.values(profiles).map(
      (profile) =>
        estimateDatabaseCost({ ...profile, engine: "mysql", access: "public", region }).total,
    );

    expect(totals[0]).toBeCloseTo(27.15, 2);
    expect(totals[1]).toBeCloseTo(49.55, 2);
    expect(totals[2]).toBeCloseTo(85.55, 2);

    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "public",
      region,
    });
    expect(estimate.lines.map((item) => item.id)).toEqual([
      "disks",
      "loadBalancer",
      "publicIps",
      "backups",
    ]);
    expect(line(estimate, "publicIps").monthly).toBeCloseTo(7.3, 2);
    expect(line(estimate, "publicIps").detail).toBe("2 × $0.005 an hour, one for each zone");
  });

  it("names backups and leaves them out of the total because they grow with the data", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.staging,
      engine: "mysql",
      access: "private",
      region,
    });

    expect(line(estimate, "backups").monthly).toBeNull();
    expect(line(estimate, "backups").detail).toBe(
      "$0.023 per GB a month, and they grow with your data",
    );
  });

  it("takes every rate from the price file and says when it was generated", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "private",
      region,
    });
    const prices = awsPrices[region];

    expect(line(estimate, "loadBalancer").monthly).toBeCloseTo(prices.loadBalancerHour * 730, 6);
    expect(estimate.pricesFrom).toBe(awsPricesGeneratedOn);
  });

  it("prices another region from its own row", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "private",
      region: "sa-east-1",
    });

    expect(line(estimate, "disks").monthly).toBeCloseTo(20 * 0.152, 2);
    expect(line(estimate, "loadBalancer").monthly).toBeCloseTo(0.034 * 730, 2);
  });

  it("counts no load balancer for a database reachable only from inside the Kubernetes cluster", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "cluster",
      region,
    });

    expect(estimate.lines.map((item) => item.id)).toEqual(["disks", "backups"]);
    expect(estimate.total).toBeCloseTo(1.6, 2);
  });

  it("counts a load balancer for each MongoDB member", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.staging,
      engine: "mongodb",
      access: "private",
      region,
    });

    expect(line(estimate, "loadBalancer").label).toBe("Load balancers");
    expect(line(estimate, "loadBalancer").detail).toBe("3 × $0.025 an hour");
    expect(line(estimate, "loadBalancer").monthly).toBeCloseTo(54.75, 2);
  });

  it("counts the public addresses of every MongoDB load balancer", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.staging,
      engine: "mongodb",
      access: "public",
      region,
    });

    expect(line(estimate, "publicIps").detail).toBe(
      "6 × $0.005 an hour, one for each zone of each load balancer",
    );
    expect(line(estimate, "publicIps").monthly).toBeCloseTo(21.9, 2);
  });
});

describe("estimateDatabaseCost without a price list", () => {
  it("shows quantities without prices when the region is unknown, and says why", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.staging,
      engine: "mysql",
      access: "public",
      region: undefined,
    });

    expect(estimate.priced).toBe(false);
    expect(estimate.total).toBeNull();
    expect(estimate.gap).toBe(
      "PDS does not know which AWS region this environment runs in, so the rows show quantities without prices.",
    );
    expect(estimate.lines.map((item) => [item.id, item.monthly, item.detail])).toEqual([
      ["disks", null, "3 × 100 GB"],
      ["loadBalancer", null, "1 load balancer"],
      ["publicIps", null, "2 addresses, one for each zone"],
      ["backups", null, "They grow with your data"],
    ]);
  });

  it("says so when the region has no price list", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "private",
      region: "europe-west1",
    });

    expect(estimate.priced).toBe(false);
    expect(estimate.gap).toBe(
      "PDS has no AWS price list for europe-west1, so the rows show quantities without prices.",
    );
    expect(estimate.lines.every((item) => item.monthly === null)).toBe(true);
  });

  it("treats an empty region as unknown", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "private",
      region: "",
    });

    expect(estimate.priced).toBe(false);
    expect(estimate.gap).toMatch(/does not know which AWS region/);
  });

  it("does not read a region name off the object prototype as a price list", () => {
    const estimate = estimateDatabaseCost({
      ...profiles.dev,
      engine: "mysql",
      access: "private",
      region: "toString",
    });

    expect(estimate.priced).toBe(false);
  });
});
