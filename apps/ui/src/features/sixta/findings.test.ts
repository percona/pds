import { describe, expect, it } from "vitest";
import {
  daysSince,
  isExhaustedDiagnosis,
  isIndexStatement,
  shownStatement,
  topFindings,
} from "./findings";
import type { SixtaFinding, SixtaRead } from "./types";

function finding(overrides: Partial<SixtaFinding> = {}): SixtaFinding {
  return {
    id: "f1",
    kind: "digest",
    title: "A finding",
    severity: "warning",
    detail: "",
    recommendation: "",
    ...overrides,
  };
}

describe("isIndexStatement", () => {
  it("accepts a CREATE INDEX and a DROP INDEX statement", () => {
    expect(isIndexStatement("CREATE INDEX idx_orders ON orders (customer_id);")).toBe(true);
    expect(isIndexStatement("create unique index concurrently i on t (a)")).toBe(true);
    expect(isIndexStatement("DROP INDEX idx_orders_old;")).toBe(true);
    expect(isIndexStatement("DROP INDEX a;\nCREATE INDEX b ON t (c);")).toBe(true);
  });

  it("refuses a setting, a table change and an empty statement", () => {
    expect(isIndexStatement("ALTER SYSTEM SET shared_buffers = '2GB';")).toBe(false);
    expect(isIndexStatement("SET GLOBAL innodb_buffer_pool_size = 1073741824;")).toBe(false);
    expect(isIndexStatement("ALTER TABLE orders ADD INDEX i (a);")).toBe(false);
    expect(isIndexStatement("DROP TABLE orders;")).toBe(false);
    expect(isIndexStatement("")).toBe(false);
    expect(isIndexStatement(undefined)).toBe(false);
  });

  it("refuses an index statement that carries another statement", () => {
    expect(isIndexStatement("CREATE INDEX i ON t (a); DROP TABLE t;")).toBe(false);
    expect(isIndexStatement("CREATE INDEXES are great")).toBe(false);
  });
});

describe("shownStatement", () => {
  it("returns the trimmed statement for an index finding and nothing for a setting", () => {
    expect(shownStatement(finding({ sql: "  CREATE INDEX i ON t (a);\n" }))).toBe(
      "CREATE INDEX i ON t (a);",
    );
    expect(shownStatement(finding({ sql: "ALTER SYSTEM SET work_mem = '64MB';" }))).toBeUndefined();
    expect(shownStatement(finding())).toBeUndefined();
  });
});

describe("topFindings", () => {
  it("keeps the three worst, critical first", () => {
    const result = topFindings([
      finding({ id: "a", severity: "info" }),
      finding({ id: "b", severity: "critical" }),
      finding({ id: "c", severity: "warning" }),
      finding({ id: "d", severity: "warning" }),
      finding({ id: "e", severity: "critical" }),
    ]);

    expect(result.map((item) => item.id)).toEqual(["b", "e", "c"]);
  });
});

describe("daysSince", () => {
  const now = new Date("2026-12-09T12:00:00Z");

  it("counts whole days from the first sight", () => {
    expect(daysSince("2026-12-06T11:00:00Z", now)).toBe(3);
    expect(daysSince("2026-12-09T06:00:00Z", now)).toBe(0);
  });

  it("is never negative and is empty for a date it cannot read", () => {
    expect(daysSince("2026-12-10T12:00:00Z", now)).toBe(0);
    expect(daysSince("not a date", now)).toBeNull();
    expect(daysSince(undefined, now)).toBeNull();
  });
});

describe("isExhaustedDiagnosis", () => {
  const read: SixtaRead = { kind: "alert", findingCount: 1, report: "", synthesis: false };

  it("is true only for an alert diagnosis whose read had no full read left", () => {
    expect(isExhaustedDiagnosis(finding({ kind: "alert" }), read)).toBe(true);
    expect(isExhaustedDiagnosis(finding({ kind: "alert" }), { ...read, synthesis: true })).toBe(
      false,
    );
    expect(isExhaustedDiagnosis(finding({ kind: "digest" }), { ...read, kind: "digest" })).toBe(
      false,
    );
    expect(isExhaustedDiagnosis(finding({ kind: "alert" }), undefined)).toBe(false);
  });
});
