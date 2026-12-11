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
});
