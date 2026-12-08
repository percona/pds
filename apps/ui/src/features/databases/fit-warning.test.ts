import { describe, expect, it } from "vitest";
import type { EnvironmentCapacity, NodeCapacity } from "@/features/environments";
import { fitShortfall } from "./fit-warning";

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

describe("fitShortfall", () => {
  it("finds nothing short when the database fits next to what already runs", () => {
    const capacity = reported(roomy, roomy, roomy);

    expect(fitShortfall(capacity, { engine: "mysql", profile: "staging" })).toBeUndefined();
    expect(fitShortfall(capacity, { engine: "postgresql", profile: "staging" })).toBeUndefined();
  });

  it("finds nothing to say when the environment reports no capacity", () => {
    expect(fitShortfall(undefined, { engine: "mysql", profile: "prod" })).toBeUndefined();
  });

  it("names the vCPU a database is short of", () => {
    // Each node keeps 10% spare, so 2000m free leaves 1800m of the 6000m three members need.
    const capacity = reported(node(2000, 16384), node(2000, 16384), node(2000, 16384));

    expect(fitShortfall(capacity, { engine: "mysql", profile: "staging" })).toEqual({
      kind: "room",
      cpuMillis: 600,
      memoryMiB: 0,
    });
  });

  it("names the memory a database is short of", () => {
    // 6000 MiB free leaves 5400 MiB a node, 16200 of the 24576 MiB three members need.
    const capacity = reported(node(4000, 6000), node(4000, 6000), node(4000, 6000));

    expect(fitShortfall(capacity, { engine: "mysql", profile: "staging" })).toEqual({
      kind: "room",
      cpuMillis: 0,
      memoryMiB: 24576 - 16200,
    });
  });

  it("names both when neither is enough", () => {
    const capacity = reported(node(2000, 6000), node(2000, 6000), node(2000, 6000));

    expect(fitShortfall(capacity, { engine: "mysql", profile: "staging" })).toEqual({
      kind: "room",
      cpuMillis: 600,
      memoryMiB: 8376,
    });
  });

  it("counts the proxy a PostgreSQL database adds", () => {
    // 2300m free leaves 2070m a node: a member's 2000m fits, the 210m of proxy after it does not.
    const capacity = reported(node(2300, 16384), node(2300, 16384), node(2300, 16384));

    expect(fitShortfall(capacity, { engine: "mysql", profile: "staging" })).toBeUndefined();
    expect(fitShortfall(capacity, { engine: "postgresql", profile: "staging" })).toEqual({
      kind: "room",
      cpuMillis: 3 * 2000 + 3 * 210 - 3 * 2070,
      memoryMiB: 0,
    });
  });

  it("says how many nodes a database needs when there are too few for its members", () => {
    const capacity = reported(roomy, roomy);

    expect(fitShortfall(capacity, { engine: "mysql", profile: "staging" })).toEqual({
      kind: "nodes",
      needed: 3,
      have: 2,
    });
  });

  it("treats an empty reading as an environment with no nodes", () => {
    expect(fitShortfall(reported(), { engine: "mysql", profile: "dev" })).toEqual({
      kind: "nodes",
      needed: 1,
      have: 0,
    });
  });

  it("says when no node has room for a member even though the totals add up", () => {
    // One node has the memory and not the CPU, the other the CPU and not the memory.
    const capacity = reported(node(2000, 2000), node(1100, 8000));

    expect(fitShortfall(capacity, { engine: "mysql", profile: "dev" })).toEqual({
      kind: "members",
      members: 1,
      cpuMillis: 1000,
      memoryMiB: 2048,
      nodesWithRoom: 0,
    });
  });

  it("says the room is split too thin when the members fit and the proxy replicas do not", () => {
    // The member takes the first node and leaves it 80m. The other has 135m. Neither holds 210m.
    const capacity = reported(node(1200, 2400), node(150, 200));

    expect(fitShortfall(capacity, { engine: "postgresql", profile: "dev" })).toEqual({
      kind: "split",
    });
  });

  it("follows the CPU and memory overrides the form holds", () => {
    const capacity = reported(roomy, roomy, roomy);

    expect(fitShortfall(capacity, { engine: "mysql", profile: "dev" })).toBeUndefined();
    expect(fitShortfall(capacity, { engine: "mysql", profile: "dev", cpuCores: 8 })).toEqual({
      kind: "members",
      members: 1,
      cpuMillis: 8000,
      memoryMiB: 2048,
      nodesWithRoom: 0,
    });
    expect(fitShortfall(capacity, { engine: "mysql", profile: "dev", memoryGb: 32 })).toEqual({
      kind: "members",
      members: 1,
      cpuMillis: 1000,
      memoryMiB: 32768,
      nodesWithRoom: 0,
    });
  });
});
