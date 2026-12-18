import { describe, expect, it } from "vitest";
import { nodeGroupLabel } from "./node-size";

describe("nodeGroupLabel", () => {
  it("names the stored node count and type", () => {
    expect(nodeGroupLabel({ nodeType: "m6i.large", nodeCount: 5 })).toBe("5 x m6i.large");
  });

  it("names what an environment built before sizes existed was built with", () => {
    expect(nodeGroupLabel({})).toBe("3 x m6i.xlarge");
  });

  it("fills only the field the answer leaves out", () => {
    expect(nodeGroupLabel({ nodeType: "r7i.xlarge" })).toBe("3 x r7i.xlarge");
    expect(nodeGroupLabel({ nodeCount: 6 })).toBe("6 x m6i.xlarge");
  });

  it("marks Spot nodes", () => {
    expect(nodeGroupLabel({ nodeType: "m6i.large", nodeCount: 5, capacityType: "SPOT" })).toBe(
      "5 x m6i.large (Spot)",
    );
  });

  it("adds nothing for on-demand nodes, or for an answer that names no capacity type", () => {
    expect(nodeGroupLabel({ nodeType: "m6i.large", nodeCount: 5, capacityType: "ON_DEMAND" })).toBe(
      "5 x m6i.large",
    );
    expect(nodeGroupLabel({ nodeType: "m6i.large", nodeCount: 5 })).toBe("5 x m6i.large");
  });

  it("marks Spot on the defaults of an answer that names no size", () => {
    expect(nodeGroupLabel({ capacityType: "SPOT" })).toBe("3 x m6i.xlarge (Spot)");
  });
});
