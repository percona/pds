import { describe, expect, it } from "vitest";
import { awsNodeTypes, awsPricedRegions, awsPrices, awsPricesGeneratedOn } from "./aws-prices";

const maxAgeDays = 180;
const dayMs = 24 * 60 * 60 * 1000;

function assertFresh(generatedOn: string, now: Date) {
  const age = Math.floor((now.getTime() - Date.parse(`${generatedOn}T00:00:00Z`)) / dayMs);
  if (!(age <= maxAgeDays)) {
    throw new Error(
      `The AWS price file was generated on ${generatedOn}, ${age} days ago. ` +
        "Rerun scripts/aws-prices.sh with AWS credentials and commit the result.",
    );
  }
}

const daysAgo = (days: number, now: Date) =>
  new Date(now.getTime() - days * dayMs).toISOString().slice(0, 10);

describe("the AWS price file", () => {
  it("was generated within the last 180 days", () => {
    assertFresh(awsPricesGeneratedOn, new Date());
  });

  it("is dated as a day", () => {
    expect(awsPricesGeneratedOn).toMatch(/^\d{4}-\d{2}-\d{2}$/);
    expect(Number.isNaN(Date.parse(awsPricesGeneratedOn))).toBe(false);
  });

  it("prices every region it lists", () => {
    expect(Object.keys(awsPrices)).toEqual([...awsPricedRegions]);
  });

  it("has a positive price for everything a region needs", () => {
    for (const region of awsPricedRegions) {
      const { nodeHour, ...rest } = awsPrices[region];
      for (const [name, price] of Object.entries(rest)) {
        expect(price, `${region} ${name}`).toBeGreaterThan(0);
      }
      for (const [type, price] of Object.entries(nodeHour)) {
        expect(price, `${region} ${type}`).toBeGreaterThan(0);
      }
    }
  });

  it("prices the default node type in every region and no type off the list", () => {
    for (const region of awsPricedRegions) {
      const types = Object.keys(awsPrices[region].nodeHour);
      expect(types, region).toContain("m6i.xlarge");
      for (const type of types) {
        expect(awsNodeTypes as readonly string[], `${region} ${type}`).toContain(type);
      }
    }
  });
});

describe("the staleness check", () => {
  const now = new Date("2026-12-07T12:00:00Z");

  it("accepts a file dated 180 days ago", () => {
    expect(() => assertFresh(daysAgo(180, now), now)).not.toThrow();
  });

  it("rejects a file dated 181 days ago and names the script to rerun", () => {
    expect(() => assertFresh(daysAgo(181, now), now)).toThrow("scripts/aws-prices.sh");
  });

  it("rejects a date it cannot read", () => {
    expect(() => assertFresh("never", now)).toThrow("scripts/aws-prices.sh");
  });
});
