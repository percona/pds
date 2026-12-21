import { Info, Minus, Plus } from "lucide-react";
import { useId } from "react";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { visibleEngines } from "@/features/databases";
import {
  canAddOne,
  customSize,
  editNodeCount,
  estimateEnvironmentCost,
  editNodeType,
  nodeCountChoices,
  nodeSpecs,
  nodeTypeLabel,
  pickSize,
  sizeOptions,
  withCount,
  type CapacityType,
  type Counts,
  type NodeRoom,
  type SizeChoice,
  type SizeId,
} from "@/features/environments";
import { profiles } from "@/features/profiles";
import { dollars } from "@/lib/aws-cost";
import { awsNodeTypes, type AwsNodeType } from "@/lib/aws-prices";
import { cn } from "@/lib/utils";
import { Disclosure } from "./connect-environment";

type SizeChoicesProps = {
  size: SizeChoice | null;
  onChange: (size: SizeChoice) => void;
  capacityType: CapacityType;
  onCapacityTypeChange: (capacityType: CapacityType) => void;
};

/** What a size's nodes add up to. */
function nodesSummary(size: Pick<SizeChoice, "nodeType" | "nodeCount">) {
  const spec = nodeSpecs[size.nodeType];

  return {
    nodes: `${size.nodeCount} x ${size.nodeType}`,
    total: `${size.nodeCount * spec.vcpu} vCPU, ${size.nodeCount * spec.memoryGiB} GiB`,
  };
}

/**
 * Small, Medium, Large or Custom, with node size, count and Spot instances
 * behind Advanced. Nothing is picked until the person picks. Spot is a choice
 * of its own: it applies to any size and never makes it Custom.
 */
export function SizeChoices({
  size,
  onChange,
  capacityType,
  onCapacityTypeChange,
}: SizeChoicesProps) {
  const group = useId();
  const typeId = useId();
  const countId = useId();
  const spotId = useId();
  const options: { id: SizeId | "custom"; label: string; size: SizeChoice | null }[] = [
    ...sizeOptions.map((option) => ({
      id: option.id,
      label: option.label,
      size: pickSize(option.id),
    })),
    { id: "custom", label: "Custom", size: size?.id === "custom" ? size : null },
  ];
  // Advanced starts from the picked size, or today's default when none is picked.
  const shown = customSize(size);

  return (
    <div className="space-y-4">
      <div role="radiogroup" aria-label="Size" className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        {options.map((option) => (
          <label
            key={option.id}
            className={cn(
              "flex cursor-pointer flex-col gap-1 rounded-lg border border-border px-4 py-3 has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-primary",
              size?.id === option.id && "border-primary bg-accent",
            )}
          >
            <span className="flex items-center gap-2">
              <input
                type="radio"
                name={group}
                className="size-4 accent-primary"
                checked={size?.id === option.id}
                onChange={() =>
                  onChange(option.id === "custom" ? customSize(size) : pickSize(option.id))
                }
              />
              <span className="text-sm font-medium">{option.label}</span>
            </span>
            {option.size ? (
              <span className="space-y-0.5 pl-6">
                <span className="block font-mono text-xs">{nodesSummary(option.size).nodes}</span>
                <span className="block font-mono text-xs text-muted-foreground">
                  {nodesSummary(option.size).total}
                </span>
              </span>
            ) : (
              <span className="pl-6 text-xs text-muted-foreground">
                Set the node size and count under Advanced.
              </span>
            )}
          </label>
        ))}
      </div>

      <Disclosure summary="Advanced">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            id={typeId}
            label="Node size"
            help="Every node in the group has this size. Monitoring needs amd64 nodes."
          >
            {(props) => (
              <NativeSelect
                {...props}
                className="font-mono"
                value={shown.nodeType}
                onChange={(event) =>
                  onChange(editNodeType(size, event.target.value as AwsNodeType))
                }
              >
                {awsNodeTypes.map((type) => (
                  <option key={type} value={type}>
                    {nodeTypeLabel(type)}
                  </option>
                ))}
              </NativeSelect>
            )}
          </Field>
          <Field
            id={countId}
            label="Node count"
            help="From 3 to 12. Three nodes keep a database's members on different nodes."
          >
            {(props) => (
              <NativeSelect
                {...props}
                className="font-mono"
                value={shown.nodeCount}
                onChange={(event) => onChange(editNodeCount(size, Number(event.target.value)))}
              >
                {nodeCountChoices.map((count) => (
                  <option key={count} value={count}>
                    {count}
                  </option>
                ))}
              </NativeSelect>
            )}
          </Field>
          <div className="flex items-start gap-2 sm:col-span-2">
            <input
              id={spotId}
              type="checkbox"
              className="mt-0.5 size-4 accent-primary"
              aria-describedby={`${spotId}-help`}
              checked={capacityType === "SPOT"}
              onChange={(event) =>
                onCapacityTypeChange(event.target.checked ? "SPOT" : "ON_DEMAND")
              }
            />
            <div className="space-y-0.5">
              <Label htmlFor={spotId}>Use Spot instances</Label>
              <p id={`${spotId}-help`} className="text-sm text-muted-foreground">
                AWS sells spare capacity at a large discount, and can take a node back with about
                two minutes&apos; notice. Databases on that node restart, and a database with one
                member is unavailable until a replacement node is ready. Use it for testing.
              </p>
            </div>
          </div>
        </div>
      </Disclosure>
    </div>
  );
}

type EstimatedCostProps = {
  size: SizeChoice | null;
  region: string;
  counts: Counts;
  capacityType: CapacityType;
};

/**
 * What the environment costs AWS each month at list prices. It follows the
 * size, the region and the databases planned, and says plainly when the price
 * file cannot price them.
 */
export function EstimatedCost({ size, region, counts, capacityType }: EstimatedCostProps) {
  const headingId = useId();
  const estimate =
    size === null ? null : estimateEnvironmentCost({ size, region, counts, capacityType });
  const total = estimate?.total ?? null;

  return (
    <section aria-labelledby={headingId} className="space-y-3">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
        <h3 id={headingId} className="text-base font-semibold">
          Estimated cost
        </h3>
        {total !== null ? (
          <p aria-live="polite" className="font-mono text-sm font-semibold">
            About {dollars(total)} a month
          </p>
        ) : null}
      </div>

      {estimate === null ? (
        <p className="text-sm text-muted-foreground">
          Choose a size to see what it costs each month.
        </p>
      ) : (
        <>
          {estimate.spotNote ? (
            <p className="text-sm text-muted-foreground">{estimate.spotNote}</p>
          ) : null}
          <ul aria-label="Cost breakdown" className="divide-y divide-border">
            {estimate.lines.map((line) => (
              <li key={line.id} className="flex items-start justify-between gap-4 py-2">
                <div className="space-y-0.5">
                  <p className="text-sm font-medium">{line.label}</p>
                  <p className="font-mono text-xs text-muted-foreground">{line.detail}</p>
                </div>
                <p className="shrink-0 font-mono text-sm">
                  {line.monthly !== null ? dollars(line.monthly) : "Not priced"}
                </p>
              </li>
            ))}
          </ul>
          <p className="text-xs text-muted-foreground">
            {estimate.priced ? (
              <>
                List prices for <span className="font-mono">{region}</span> as of{" "}
                <span className="font-mono">{estimate.pricesFrom}</span>. Excludes backups, data
                transfer and load balancers.
              </>
            ) : (
              estimate.gap
            )}
          </p>
        </>
      )}
    </section>
  );
}

type PlanCountersProps = {
  size: SizeChoice | null;
  rooms: NodeRoom[];
  counts: Counts;
  trimmed: string;
  onChange: (counts: Counts) => void;
};

/**
 * How many databases of each kind the size is meant to hold. It is a plan for
 * this page only: nothing here is saved or created.
 */
export function PlanCounters({ size, rooms, counts, trimmed, onChange }: PlanCountersProps) {
  if (size === null) {
    return (
      <p className="text-sm text-muted-foreground">
        Choose a size to see how many databases fit on it.
      </p>
    );
  }

  return (
    <div className="space-y-3">
      <p className="text-sm text-muted-foreground">
        Plan how many databases this size should hold. Plus is off when one more would not fit.
        Nothing here is saved or created.
      </p>
      <Table aria-label="Databases to plan for">
        <TableHeader>
          <TableRow>
            <TableHead>Profile</TableHead>
            {visibleEngines.map((engine) => (
              <TableHead key={engine.id}>{engine.label}</TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {profiles.map((profile) => (
            <TableRow key={profile.id}>
              <TableCell className="text-sm font-medium">{profile.label}</TableCell>
              {visibleEngines.map((engine) => {
                const count = counts[profile.id]?.[engine.id] ?? 0;
                const name = `${profile.label} ${engine.label} database`;

                return (
                  <TableCell key={engine.id}>
                    <div className="flex items-center gap-2">
                      <Button
                        type="button"
                        variant="outline"
                        size="icon"
                        className="size-8"
                        aria-label={`Remove a ${name}`}
                        disabled={count === 0}
                        onClick={() =>
                          onChange(withCount(counts, profile.id, engine.id, count - 1))
                        }
                      >
                        <Minus className="size-4" strokeWidth={1.5} aria-hidden="true" />
                      </Button>
                      <span
                        className="w-6 text-center font-mono text-sm tabular-nums"
                        aria-label={`${name}s planned`}
                      >
                        {count}
                      </span>
                      <Button
                        type="button"
                        variant="outline"
                        size="icon"
                        className="size-8"
                        aria-label={`Add a ${name}`}
                        disabled={!canAddOne(rooms, counts, profile.id, engine.id)}
                        onClick={() =>
                          onChange(withCount(counts, profile.id, engine.id, count + 1))
                        }
                      >
                        <Plus className="size-4" strokeWidth={1.5} aria-hidden="true" />
                      </Button>
                    </div>
                  </TableCell>
                );
              })}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {trimmed ? (
        <p role="status" className="flex items-start gap-2 text-sm">
          <Info
            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
            strokeWidth={1.5}
            aria-hidden="true"
          />
          {trimmed}
        </p>
      ) : null}
    </div>
  );
}
