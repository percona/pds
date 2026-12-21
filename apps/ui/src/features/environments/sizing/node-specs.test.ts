import { describe, expect, it } from "vitest";
import { awsNodeTypes } from "@/lib/aws-prices";
import { nodeAllocatable, nodeSpecs, nodeTypeLabel } from "./node-specs";

describe("node specs", () => {
  it("describes every node type a managed environment offers", () => {
    for (const type of awsNodeTypes) {
      expect(nodeSpecs[type].vcpu).toBeGreaterThan(0);
      expect(nodeSpecs[type].memoryGiB).toBeGreaterThan(0);
    }
  });

  it("labels a node type with its vCPUs and memory", () => {
    expect(nodeTypeLabel("m6i.xlarge")).toBe("m6i.xlarge: 4 vCPU, 16 GiB");
    expect(nodeTypeLabel("r7i.xlarge")).toBe("r7i.xlarge: 4 vCPU, 32 GiB");
  });
});

describe("node allocatable", () => {
  it("matches the measured reading of a t3.2xlarge node", () => {
    const room = nodeAllocatable("t3.2xlarge");

    expect(room.cpuMillis).toBe(7910);
    expect(Math.abs(room.memoryMiB - 30729)).toBeLessThanOrEqual(5);
  });

  it("holds back what EKS holds back of the first cores", () => {
    expect(nodeAllocatable("m6i.large").cpuMillis).toBe(1930);
    expect(nodeAllocatable("m6i.xlarge").cpuMillis).toBe(3920);
    expect(nodeAllocatable("m6i.2xlarge").cpuMillis).toBe(7910);
  });

  it("keeps less memory for a node that allows fewer pods", () => {
    const large = nodeAllocatable("m6i.large");

    expect(large.memoryMiB).toBeLessThan(8 * 1024);
    expect(large.memoryMiB).toBeGreaterThan(7 * 1024);
  });

  it("gives a larger node of the same family more room", () => {
    const small = nodeAllocatable("m6i.large");
    const medium = nodeAllocatable("m6i.xlarge");
    const large = nodeAllocatable("m6i.2xlarge");

    expect(medium.cpuMillis).toBeGreaterThan(small.cpuMillis);
    expect(large.memoryMiB).toBeGreaterThan(medium.memoryMiB);
  });
});
