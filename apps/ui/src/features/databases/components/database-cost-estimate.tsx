import { useId } from "react";
import { dollars } from "@/lib/aws-cost";
import { estimateDatabaseCost } from "../cost";
import type { DatabaseCostInput } from "../cost";

/**
 * What the database being created adds to the AWS bill each month. It follows
 * the profile, the storage and the access the form holds, and says plainly
 * what it could not price.
 */
export function DatabaseCostEstimate(props: DatabaseCostInput) {
  const headingId = useId();
  const estimate = estimateDatabaseCost(props);

  return (
    <section aria-labelledby={headingId} className="space-y-3">
      <div className="space-y-1">
        <h2 id={headingId} className="text-base font-semibold">
          What this database adds each month
        </h2>
        <p className="text-sm text-muted-foreground">
          {estimate.priced ? (
            <>
              In <span className="font-mono">{props.region}</span>, at on-demand AWS prices checked{" "}
              {estimate.pricesFrom}. The environment&apos;s nodes are already paid for.
            </>
          ) : (
            estimate.gap
          )}
        </p>
      </div>

      <ul className="divide-y divide-border rounded-lg border border-border bg-card">
        {estimate.lines.map((line) => (
          <li key={line.id} className="flex items-start justify-between gap-4 px-4 py-3">
            <div className="space-y-0.5">
              <p className="text-sm font-medium">{line.label}</p>
              <p className="font-mono text-xs text-muted-foreground">{line.detail}</p>
            </div>
            <p className="shrink-0 font-mono text-sm">
              {line.monthly !== null
                ? dollars(line.monthly)
                : estimate.priced
                  ? "Not in the total"
                  : "Not priced"}
            </p>
          </li>
        ))}
      </ul>

      {estimate.total !== null ? (
        <div aria-live="polite" className="space-y-0.5">
          <p className="font-mono text-sm font-semibold">About {dollars(estimate.total)} a month</p>
          <p className="text-xs text-muted-foreground">Before backups and traffic.</p>
        </div>
      ) : null}
    </section>
  );
}
