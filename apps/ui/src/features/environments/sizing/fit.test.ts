import { describe, expect, it } from "vitest";
import { profiles } from "@/features/profiles";
import { pickSize, type SizeChoice } from "./environment-size";
import {
  canAddOne,
  databasePods,
  fitsCounts,
  fitsPods,
  planningRooms,
  platformShare,
  removedSentence,
  trimToFit,
  withSpare,
  type Counts,
} from "./fit";

const small = planningRooms(pickSize("small"));
const medium = planningRooms(pickSize("medium"));
const large = planningRooms(pickSize("large"));

function custom(nodeType: SizeChoice["nodeType"], nodeCount: number): SizeChoice {
  return { id: "custom", nodeType, nodeCount };
}

describe("what a database needs", () => {
  it("takes each member's CPU and memory from the database profile", () => {
    for (const profile of profiles) {
      const members = databasePods("mysql", profile.id, "db").filter((pod) => pod.spread);

      expect(members).toHaveLength(profile.members);
      for (const pod of members) {
        expect(pod.cpuMillis).toBe(profile.cpuCores * 1000);
        expect(pod.memoryMiB).toBe(profile.memoryGb * 1024);
      }
    }
  });

  it("keeps a database's members on different nodes", () => {
    const pods = databasePods("mysql", "prod", "db");

    expect(new Set(pods.map((pod) => pod.spread)).size).toBe(1);
  });

  it("reserves nothing for a MySQL database's proxy and sidecars", () => {
    expect(databasePods("mysql", "staging", "db")).toHaveLength(3);
  });

  it("adds 0.3 vCPU for each MongoDB member's backup agent", () => {
    const pods = databasePods("mongodb", "dev", "db");

    expect(pods).toEqual([{ cpuMillis: 1300, memoryMiB: 2048, spread: "db" }]);
  });

  it("reserves 0.21 vCPU and 0.13 GiB for each replica of a PostgreSQL database's proxy", () => {
    const pods = databasePods("postgresql", "staging", "db");
    const proxies = pods.filter((pod) => !pod.spread);

    expect(proxies).toHaveLength(3);
    for (const proxy of proxies) {
      expect(proxy.cpuMillis).toBe(210);
      expect(proxy.memoryMiB).toBe(Math.round(0.13 * 1024));
    }
  });
});

describe("the room a size leaves for databases", () => {
  it("splits the platform's total evenly across the nodes", () => {
    const three = platformShare(3);
    const four = platformShare(4);

    expect(three.cpuMillis * 3).toBeCloseTo(2220, -1);
    expect(four.cpuMillis * 4).toBeCloseTo(2400, -1);
    expect(three.memoryMiB * 3).toBeCloseTo(2335, -1);
    expect(four.memoryMiB).toBeLessThan(three.memoryMiB);
  });

  it("has one room per node", () => {
    expect(planningRooms(custom("m6i.xlarge", 7))).toHaveLength(7);
  });

  it("keeps 10% of what the platform leaves free", () => {
    const share = platformShare(3);
    const free = { cpuMillis: 3920 - share.cpuMillis, memoryMiB: 14867 - share.memoryMiB };
    const room = withSpare(free);

    expect(room.cpuMillis).toBe(Math.floor(free.cpuMillis * 0.9));
    expect(room.memoryMiB).toBe(Math.floor(free.memoryMiB * 0.9));
  });

  it("is empty when the platform alone does not fit on a node", () => {
    expect(withSpare({ cpuMillis: -5, memoryMiB: -5 })).toEqual({ cpuMillis: 0, memoryMiB: 0 });
  });
});

describe("what each size holds", () => {
  const one = (profile: "dev" | "staging" | "prod", engine: "mysql" | "postgresql" = "mysql") =>
    ({ [profile]: { [engine]: 1 } }) as Counts;

  it("Small holds Dev databases only", () => {
    expect(fitsCounts(small, one("dev"))).toBe(true);
    expect(fitsCounts(small, one("staging"))).toBe(false);
    expect(fitsCounts(small, one("prod"))).toBe(false);
  });

  it("Small holds one Dev database per node, three in all", () => {
    expect(fitsCounts(small, { dev: { mysql: 3 } })).toBe(true);
    expect(fitsCounts(small, { dev: { mysql: 4 } })).toBe(false);
  });

  it("Medium holds one Staging database and nothing else beside it", () => {
    expect(fitsCounts(medium, one("staging"))).toBe(true);
    expect(fitsCounts(medium, { staging: { mysql: 2 } })).toBe(false);
    expect(fitsCounts(medium, one("prod"))).toBe(false);
    expect(fitsCounts(medium, { staging: { mysql: 1 }, dev: { mysql: 1 } })).toBe(false);
  });

  it("Large holds one Prod and one Staging database", () => {
    expect(fitsCounts(large, { prod: { mysql: 1 }, staging: { mysql: 1 } })).toBe(true);
    expect(fitsCounts(large, { prod: { mysql: 2 } })).toBe(false);
    expect(
      fitsCounts(large, { staging: { mysql: 1 }, prod: { mysql: 1 }, dev: { mysql: 1 } }),
    ).toBe(false);
  });

  it("Large still holds them when both databases are PostgreSQL", () => {
    expect(fitsCounts(large, { prod: { postgresql: 1 }, staging: { postgresql: 1 } })).toBe(true);
  });

  it("Small holds fewer PostgreSQL Dev databases than MySQL ones, because of their proxies", () => {
    expect(fitsCounts(small, { dev: { postgresql: 2 } })).toBe(true);
    expect(fitsCounts(small, { dev: { postgresql: 3 } })).toBe(false);
  });

  it("holds more on more nodes", () => {
    const six = planningRooms(custom("m6i.xlarge", 6));

    expect(fitsCounts(six, { staging: { mysql: 2 } })).toBe(true);
    expect(fitsCounts(six, { staging: { mysql: 3 } })).toBe(false);
  });

  it("holds more on larger nodes of another family", () => {
    expect(fitsCounts(planningRooms(custom("r7i.xlarge", 3)), one("prod"))).toBe(false);
    expect(fitsCounts(planningRooms(custom("r7i.xlarge", 3)), one("staging"))).toBe(true);
  });

  it("holds nothing but the empty set on a node count with no room", () => {
    expect(fitsCounts([], {})).toBe(true);
    expect(fitsCounts([], one("dev"))).toBe(false);
  });

  it("packs several pods onto the nodes that remain, without splitting a database's members", () => {
    const rooms = [
      { cpuMillis: 2000, memoryMiB: 8192 },
      { cpuMillis: 2000, memoryMiB: 8192 },
    ];

    expect(fitsPods(rooms, databasePods("mysql", "staging", "db"))).toBe(false);
  });
});

describe("one more database", () => {
  it("is allowed while it fits", () => {
    expect(canAddOne(small, {}, "dev", "mysql")).toBe(true);
    expect(canAddOne(small, { dev: { mysql: 2 } }, "dev", "mysql")).toBe(true);
  });

  it("is refused once it would not fit", () => {
    expect(canAddOne(small, { dev: { mysql: 3 } }, "dev", "mysql")).toBe(false);
    expect(canAddOne(medium, { staging: { mysql: 1 } }, "staging", "mysql")).toBe(false);
  });

  it("looks at the whole grid, not the cell", () => {
    expect(canAddOne(large, { prod: { mysql: 1 } }, "staging", "mysql")).toBe(true);
    expect(
      canAddOne(large, { prod: { mysql: 1 }, staging: { mysql: 1 } }, "dev", "postgresql"),
    ).toBe(false);
  });
});

describe("trimming databases to a size", () => {
  it("keeps everything that fits and removes nothing", () => {
    const counts: Counts = { prod: { mysql: 1 }, staging: { mysql: 1 } };

    expect(trimToFit(large, counts)).toEqual({ counts, removed: [] });
  });

  it("removes the biggest database first", () => {
    const counts: Counts = { prod: { mysql: 1 }, staging: { mysql: 1 }, dev: { mysql: 1 } };
    const trimmed = trimToFit(small, counts);

    expect(trimmed.removed).toEqual([
      { profile: "prod", engine: "mysql", count: 1 },
      { profile: "staging", engine: "mysql", count: 1 },
    ]);
    expect(trimmed.counts.dev?.mysql).toBe(1);
    expect(trimmed.counts.prod?.mysql ?? 0).toBe(0);
    expect(trimmed.counts.staging?.mysql ?? 0).toBe(0);
    expect(fitsCounts(small, trimmed.counts)).toBe(true);
  });

  it("stops as soon as what is left fits", () => {
    const counts: Counts = { prod: { mysql: 1 }, staging: { mysql: 1 } };
    const trimmed = trimToFit(medium, counts);

    expect(trimmed.removed).toEqual([{ profile: "prod", engine: "mysql", count: 1 }]);
    expect(trimmed.counts.staging?.mysql).toBe(1);
  });

  it("removes a PostgreSQL database before a MySQL one of the same profile", () => {
    const counts: Counts = { staging: { mysql: 1, postgresql: 1 } };
    const trimmed = trimToFit(medium, counts);

    expect(trimmed.removed).toEqual([{ profile: "staging", engine: "postgresql", count: 1 }]);
    expect(trimmed.counts.staging).toEqual({ mysql: 1, postgresql: 0 });
  });

  it("counts several removals of the same kind together", () => {
    const trimmed = trimToFit(small, { dev: { mysql: 5 } });

    expect(trimmed.removed).toEqual([{ profile: "dev", engine: "mysql", count: 2 }]);
    expect(trimmed.counts.dev?.mysql).toBe(3);
  });

  it("does not change the counts it was given", () => {
    const counts: Counts = { prod: { mysql: 2 } };
    trimToFit(small, counts);

    expect(counts).toEqual({ prod: { mysql: 2 } });
  });
});

describe("the sentence that says what was removed", () => {
  it("names each kind with its count", () => {
    expect(
      removedSentence([
        { profile: "prod", engine: "postgresql", count: 1 },
        { profile: "dev", engine: "mysql", count: 2 },
      ]),
    ).toBe(
      "Removed 1 Prod PostgreSQL database and 2 Dev MySQL databases because the new size has less room.",
    );
  });

  it("is empty when nothing was removed", () => {
    expect(removedSentence([])).toBe("");
  });
});
