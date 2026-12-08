import { TriangleAlert } from "lucide-react";
import type { ReactNode } from "react";
import type { EnvironmentCapacity } from "@/features/environments";
import { fitShortfall } from "../fit-warning";
import type { FitInput, FitShortfall } from "../fit-warning";

type DatabaseFitWarningProps = FitInput & {
  /** What the environment's nodes last reported. Undefined when it reported nothing. */
  capacity: EnvironmentCapacity | undefined;
};

function Num({ children }: { children: ReactNode }) {
  return <span className="font-mono">{children}</span>;
}

/** A whole number or one decimal: 2, 0.6, 8.2. */
function plain(value: number): string {
  return String(Number(value.toFixed(1)));
}

/** Rounded up to a tenth, so a shortfall is never shown as zero. */
function upToTenth(value: number): string {
  return String(Math.ceil(value * 10 - 1e-9) / 10);
}

function vcpus(millis: number): string {
  return plain(millis / 1000);
}

function gibibytes(mebibytes: number): string {
  return plain(mebibytes / 1024);
}

function nodeCount(count: number): string {
  return count === 1 ? "1 node" : `${count} nodes`;
}

function Detail({ shortfall }: { shortfall: FitShortfall }) {
  switch (shortfall.kind) {
    case "nodes":
      return (
        <>
          It needs <Num>{nodeCount(shortfall.needed)}</Num>, one for each member, and the
          environment has {shortfall.have === 0 ? "none" : <Num>{shortfall.have}</Num>}.
        </>
      );
    case "room": {
      const parts: ReactNode[] = [];
      if (shortfall.cpuMillis > 0) {
        parts.push(
          <>
            <Num>{upToTenth(shortfall.cpuMillis / 1000)}</Num> more vCPU
          </>,
        );
      }
      if (shortfall.memoryMiB > 0) {
        parts.push(
          <>
            <Num>{upToTenth(shortfall.memoryMiB / 1024)} GiB</Num> more memory
          </>,
        );
      }

      return (
        <>
          It needs {parts[0]}
          {parts[1] ? <> and {parts[1]}</> : null} than the nodes have free.
        </>
      );
    }
    case "members": {
      const holders =
        shortfall.nodesWithRoom === 0 ? (
          "no node has that"
        ) : shortfall.nodesWithRoom === 1 ? (
          <>
            <Num>1</Num> node has that
          </>
        ) : (
          <>
            <Num>{shortfall.nodesWithRoom}</Num> nodes have that
          </>
        );

      return (
        <>
          {shortfall.members === 1 ? (
            "Its member needs "
          ) : (
            <>
              Each of its <Num>{shortfall.members}</Num> members needs{" "}
            </>
          )}
          <Num>{vcpus(shortfall.cpuMillis)}</Num> vCPU and{" "}
          <Num>{gibibytes(shortfall.memoryMiB)}</Num> GiB free on{" "}
          {shortfall.members === 1 ? "one node" : "a node of its own"}, and {holders}.
        </>
      );
    }
    case "split":
      return (
        <>The free room is split across the nodes in a way that leaves no place for all of it.</>
      );
  }
}

/**
 * Warns that the database being created will not fit on the nodes the
 * environment has, and by how much. It is a warning, never a refusal: the
 * database stays pending until nodes are added. It renders nothing when the
 * database fits, and nothing when the environment reported no capacity.
 */
export function DatabaseFitWarning({ capacity, ...input }: DatabaseFitWarningProps) {
  const shortfall = fitShortfall(capacity, input);
  if (!shortfall) {
    return null;
  }

  return (
    <div
      role="status"
      className="flex items-start gap-3 rounded-lg border border-border bg-card px-4 py-3"
    >
      <TriangleAlert
        className="mt-0.5 size-4 shrink-0 text-warning"
        strokeWidth={1.5}
        aria-hidden="true"
      />
      <div className="space-y-0.5">
        <p className="text-sm font-medium">
          This database will not fit on the environment&apos;s current nodes. It stays pending until
          nodes are added.
        </p>
        <p className="text-sm text-muted-foreground">
          <Detail shortfall={shortfall} />
        </p>
      </div>
    </div>
  );
}
