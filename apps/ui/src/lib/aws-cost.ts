import { awsPricedRegions } from "./aws-prices";
import type { AwsPricedRegion } from "./aws-prices";

/** AWS bills a month as 730 hours. */
export const hoursPerMonth = 730;

/** An amount in US dollars, to the cent. */
export function dollars(amount: number): string {
  return `$${amount.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
}

/** A price keeps the digits AWS prices it with, and at least two. */
export function rate(amount: number): string {
  return `$${amount.toFixed(Math.max(2, (String(amount).split(".")[1] ?? "").length))}`;
}

/** The region as the price file knows it, or nothing when the file does not cover it. */
export function pricedRegion(region: string | undefined): AwsPricedRegion | undefined {
  return awsPricedRegions.find((candidate) => candidate === region);
}
