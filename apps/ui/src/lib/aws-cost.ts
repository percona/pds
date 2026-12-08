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
