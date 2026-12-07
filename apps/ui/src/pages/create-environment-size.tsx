import { Info, Minus, Plus } from "lucide-react";
import { useId } from "react";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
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
  editNodeType,
  nodeCountChoices,
  nodeSpecs,
  nodeTypeLabel,
  pickSize,
  sizeOptions,
  withCount,
  type Counts,
  type NodeRoom,
  type SizeChoice,
  type SizeId,
} from "@/features/environments";
import { profiles } from "@/features/profiles";
import { awsNodeTypes, type AwsNodeType } from "@/lib/aws-prices";
import { cn } from "@/lib/utils";
import { Disclosure } from "./connect-environment";

type SizeChoicesProps = {
  size: SizeChoice | null;
  onChange: (size: SizeChoice) => void;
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
 * Small, Medium, Large or Custom, with node size and count behind Advanced.
 * Nothing is picked until the person picks.
 */
export function SizeChoices({ size, onChange }: SizeChoicesProps) {
  const group = useId();
  const typeId = useId();
  const countId = useId();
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
        </div>
      </Disclosure>
    </div>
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
