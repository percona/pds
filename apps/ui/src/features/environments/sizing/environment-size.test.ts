import { describe, expect, it } from "vitest";
import { awsNodeTypes } from "@/lib/aws-prices";
import {
  customSize,
  editNodeCount,
  editNodeType,
  maxNodeCount,
  minNodeCount,
  nodeCountChoices,
  pickSize,
  sizeOptions,
  sizeVcpus,
  type SizeChoice,
} from "./environment-size";

describe("the size options", () => {
  it("are Small, Medium and Large, each on three nodes", () => {
    expect(sizeOptions.map((option) => [option.label, option.nodeType, option.nodeCount])).toEqual([
      ["Small", "m6i.large", 3],
      ["Medium", "m6i.xlarge", 3],
      ["Large", "m6i.2xlarge", 3],
    ]);
  });

  it("use only node types the control plane accepts, within its count range", () => {
    for (const option of sizeOptions) {
      expect(awsNodeTypes).toContain(option.nodeType);
      expect(option.nodeCount).toBeGreaterThanOrEqual(minNodeCount);
      expect(option.nodeCount).toBeLessThanOrEqual(maxNodeCount);
    }
  });

  it("count from 3 to 12 nodes", () => {
    expect(minNodeCount).toBe(3);
    expect(maxNodeCount).toBe(12);
    expect(nodeCountChoices).toEqual([3, 4, 5, 6, 7, 8, 9, 10, 11, 12]);
  });
});

describe("choosing a size", () => {
  it("picks a size with its node type and count", () => {
    expect(pickSize("large")).toEqual({ id: "large", nodeType: "m6i.2xlarge", nodeCount: 3 });
  });

  it("turns the size into Custom when the node size is edited", () => {
    const choice = editNodeType(pickSize("small"), "t3.xlarge");

    expect(choice).toEqual({ id: "custom", nodeType: "t3.xlarge", nodeCount: 3 });
  });

  it("turns the size into Custom when the node count is edited, keeping the node size", () => {
    const choice = editNodeCount(pickSize("large"), 7);

    expect(choice).toEqual({ id: "custom", nodeType: "m6i.2xlarge", nodeCount: 7 });
  });

  it("stays Custom when an edit lands on the values of a size", () => {
    const choice = editNodeType(editNodeType(pickSize("small"), "t3.xlarge"), "m6i.large");

    expect(choice.id).toBe("custom");
  });

  it("starts Custom from today's default when nothing was picked", () => {
    expect(editNodeCount(null, 5)).toEqual({ id: "custom", nodeType: "m6i.xlarge", nodeCount: 5 });
    expect(customSize(null)).toEqual({ id: "custom", nodeType: "m6i.xlarge", nodeCount: 3 });
  });

  it("keeps the current values when Custom is picked itself", () => {
    const current: SizeChoice = pickSize("medium");

    expect(customSize(current)).toEqual({ id: "custom", nodeType: "m6i.xlarge", nodeCount: 3 });
  });

  it("clamps a node count outside the range the control plane accepts", () => {
    expect(editNodeCount(null, 2).nodeCount).toBe(3);
    expect(editNodeCount(null, 40).nodeCount).toBe(12);
    expect(editNodeCount(null, 4.6).nodeCount).toBe(5);
  });
});

describe("a size's vCPUs", () => {
  it("is the node count times the node type's vCPUs", () => {
    expect(sizeVcpus(pickSize("small"))).toBe(6);
    expect(sizeVcpus(pickSize("medium"))).toBe(12);
    expect(sizeVcpus(pickSize("large"))).toBe(24);
    expect(sizeVcpus(editNodeCount(editNodeType(null, "r7i.xlarge"), 12))).toBe(48);
  });
});
