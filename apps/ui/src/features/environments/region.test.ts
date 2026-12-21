import { describe, expect, it } from "vitest";
import { environmentRegion } from "./region";
import type { Environment, NodeCapacity } from "./types";

const base: Environment = { name: "spoke-a", status: "connected" };

function node(overrides: Partial<NodeCapacity> = {}): NodeCapacity {
  return {
    allocatableCpuMillis: 3920,
    allocatableMemoryBytes: 15_000_000_000,
    requestedCpuMillis: 1000,
    requestedMemoryBytes: 2_000_000_000,
    ...overrides,
  };
}

describe("environmentRegion", () => {
  it("is the region of a managed environment", () => {
    expect(environmentRegion({ ...base, origin: "managed", region: "us-west-2" })).toBe(
      "us-west-2",
    );
  });

  it("is the region its nodes report when the environment names none", () => {
    const capacity = {
      at: "2026-12-07T10:00:00Z",
      nodes: [node(), node({ region: "eu-west-1" }), node({ region: "eu-west-1" })],
    };

    expect(environmentRegion({ ...base, capacity })).toBe("eu-west-1");
  });

  it("prefers the region the environment names over the one its nodes report", () => {
    const capacity = { at: "2026-12-07T10:00:00Z", nodes: [node({ region: "eu-west-1" })] };

    expect(environmentRegion({ ...base, region: "us-west-2", capacity })).toBe("us-west-2");
  });

  it("is unknown when nothing says where the environment runs", () => {
    expect(environmentRegion(base)).toBeUndefined();
    expect(
      environmentRegion({ ...base, capacity: { at: "2026-12-07T10:00:00Z", nodes: [] } }),
    ).toBeUndefined();
    expect(
      environmentRegion({ ...base, capacity: { at: "2026-12-07T10:00:00Z", nodes: [node()] } }),
    ).toBeUndefined();
  });

  it("is unknown for an environment that is not loaded", () => {
    expect(environmentRegion(undefined)).toBeUndefined();
  });
});
