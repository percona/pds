import { describe, expect, it } from "vitest";
import { dollars, hoursPerMonth, pricedRegion, rate } from "./aws-cost";

describe("pricedRegion", () => {
  it("returns a region the price file covers", () => {
    expect(pricedRegion("us-west-2")).toBe("us-west-2");
  });

  it("returns nothing for a region it does not cover, or none at all", () => {
    expect(pricedRegion("ap-south-1")).toBeUndefined();
    expect(pricedRegion("")).toBeUndefined();
    expect(pricedRegion(undefined)).toBeUndefined();
  });
});

describe("dollars", () => {
  it("shows cents and groups thousands", () => {
    expect(dollars(18.25)).toBe("$18.25");
    expect(dollars(1107.5)).toBe("$1,107.50");
    expect(dollars(0)).toBe("$0.00");
  });
});

describe("rate", () => {
  it("keeps the digits AWS prices it with, and at least two", () => {
    expect(rate(0.1)).toBe("$0.10");
    expect(rate(0.025)).toBe("$0.025");
    expect(rate(0.3328)).toBe("$0.3328");
  });
});

describe("hoursPerMonth", () => {
  it("is the 730 hours AWS bills a month as", () => {
    expect(hoursPerMonth).toBe(730);
  });
});
