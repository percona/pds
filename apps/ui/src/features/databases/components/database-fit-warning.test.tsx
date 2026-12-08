import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { EnvironmentCapacity, NodeCapacity } from "@/features/environments";
import { renderWithProviders } from "@/test/utils";
import { DatabaseFitWarning } from "./database-fit-warning";

const mebibyte = 1024 * 1024;

/** A node with this much room left after what already runs on it. */
function node(freeCpuMillis: number, freeMemoryMiB: number): NodeCapacity {
  return {
    instanceType: "m6i.xlarge",
    region: "us-west-2",
    allocatableCpuMillis: freeCpuMillis + 1000,
    allocatableMemoryBytes: (freeMemoryMiB + 2048) * mebibyte,
    requestedCpuMillis: 1000,
    requestedMemoryBytes: 2048 * mebibyte,
  };
}

function reported(...nodes: NodeCapacity[]): EnvironmentCapacity {
  return { at: "2026-12-08T09:00:00Z", nodes };
}

const roomy = node(4000, 16384);
const lead =
  "This database will not fit on the environment's current nodes. It stays pending until nodes are added.";

function warning() {
  return screen.getByRole("status");
}

/** The warning's paragraphs read one after the other, with a space between. */
function warningText() {
  return Array.from(warning().querySelectorAll("p"))
    .map((paragraph) => paragraph.textContent)
    .join(" ");
}

describe("DatabaseFitWarning", () => {
  it("shows nothing when the database fits", () => {
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(roomy, roomy, roomy)}
        engine="mysql"
        profile="staging"
      />,
    );

    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.queryByText(/will not fit/)).not.toBeInTheDocument();
  });

  it("shows nothing when the environment reports no capacity", () => {
    renderWithProviders(<DatabaseFitWarning capacity={undefined} engine="mysql" profile="prod" />);

    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.queryByText(/will not fit/)).not.toBeInTheDocument();
  });

  it("says it stays pending and names the vCPU it is short of", () => {
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(node(2000, 16384), node(2000, 16384), node(2000, 16384))}
        engine="mysql"
        profile="staging"
      />,
    );

    expect(warningText()).toContain(`${lead} It needs 0.6 more vCPU than the nodes have free.`);
  });

  it("names the memory it is short of in GiB", () => {
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(node(4000, 6000), node(4000, 6000), node(4000, 6000))}
        engine="mysql"
        profile="staging"
      />,
    );

    expect(warningText()).toContain(
      `${lead} It needs 8.2 GiB more memory than the nodes have free.`,
    );
  });

  it("names both when both are short", () => {
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(node(2000, 6000), node(2000, 6000), node(2000, 6000))}
        engine="mysql"
        profile="staging"
      />,
    );

    expect(warningText()).toContain(
      `${lead} It needs 0.6 more vCPU and 8.2 GiB more memory than the nodes have free.`,
    );
  });

  it("rounds a shortfall up, so a small one is never shown as zero", () => {
    // The nodes leave 1800m, 1800m and 2399m: 1m short of the 6000m three members need.
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(node(2000, 16384), node(2000, 16384), node(2666, 16384))}
        engine="mysql"
        profile="staging"
      />,
    );

    expect(warningText()).toContain("It needs 0.1 more vCPU than the nodes have free.");
  });

  it("says how many nodes it needs when there are too few for its members", () => {
    renderWithProviders(
      <DatabaseFitWarning capacity={reported(roomy, roomy)} engine="mysql" profile="staging" />,
    );

    expect(warningText()).toContain(
      `${lead} It needs 3 nodes, one for each member, and the environment has 2.`,
    );
  });

  it("says the environment has no nodes when it reports an empty list", () => {
    renderWithProviders(<DatabaseFitWarning capacity={reported()} engine="mysql" profile="dev" />);

    expect(warningText()).toContain(
      `${lead} It needs 1 node, one for each member, and the environment has none.`,
    );
  });

  it("says what each member needs when no node has room for one in a piece", () => {
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(node(2000, 2000), node(1100, 8000))}
        engine="mysql"
        profile="dev"
      />,
    );

    expect(warningText()).toContain(
      `${lead} Its member needs 1 vCPU and 2 GiB free on one node, and no node has that.`,
    );
  });

  it("counts the nodes that have room for each member", () => {
    // Two nodes leave 4500m and 18000 MiB. Four more leave 3150m, too little for a 4 vCPU member.
    const big = node(5000, 20000);
    const mid = node(3500, 20000);
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(big, big, mid, mid, mid, mid)}
        engine="mysql"
        profile="prod"
      />,
    );

    expect(warningText()).toContain(
      `${lead} Each of its 3 members needs 4 vCPU and 16 GiB free on a node of its own, and 2 nodes have that.`,
    );
  });

  it("says the room is split too thin when nothing can be named", () => {
    renderWithProviders(
      <DatabaseFitWarning
        capacity={reported(node(1200, 2400), node(150, 200))}
        engine="postgresql"
        profile="dev"
      />,
    );

    expect(warningText()).toContain(
      `${lead} The free room is split across the nodes in a way that leaves no place for all of it.`,
    );
  });

  it("follows the overrides it is given", () => {
    const capacity = reported(roomy, roomy, roomy);
    const { rerender } = renderWithProviders(
      <DatabaseFitWarning capacity={capacity} engine="mysql" profile="dev" />,
    );
    expect(screen.queryByRole("status")).not.toBeInTheDocument();

    rerender(<DatabaseFitWarning capacity={capacity} engine="mysql" profile="dev" cpuCores={8} />);

    expect(warningText()).toContain("Its member needs 8 vCPU and 2 GiB free on one node");
  });

  it("marks the warning with an icon as well as text", () => {
    renderWithProviders(<DatabaseFitWarning capacity={reported()} engine="mysql" profile="dev" />);

    expect(warning().querySelector("svg")).toHaveAttribute("aria-hidden", "true");
  });
});
