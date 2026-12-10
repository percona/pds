import type { DatabaseSixta, SixtaFinding, SixtaRead } from "./types";

/** How many findings the block shows. The rest are in the reports. */
export const shownFindings = 3;

const rank = { critical: 3, warning: 2, info: 1 } as const;

const day = 24 * 60 * 60 * 1000;

/** The statements the console shows. Anything else Sixta sends stays unseen. */
const indexStatement = /^(create\s+(unique\s+)?index\b|drop\s+index\b)/i;

/**
 * True when every statement in the text creates or drops an index. A setting
 * change, or an index statement with something else behind it, fails: PDS
 * manages settings through the operator, and nothing here runs a statement.
 */
export function isIndexStatement(sql: string | undefined): boolean {
  if (!sql || sql.trim() === "") {
    return false;
  }
  const statements = sql
    .split(";")
    .map((part) => part.trim())
    .filter((part) => part !== "");

  return statements.length > 0 && statements.every((part) => indexStatement.test(part));
}

/** The statement to show for a finding, or undefined when it has none to show. */
export function shownStatement(finding: SixtaFinding): string | undefined {
  return isIndexStatement(finding.sql) ? finding.sql?.trim() : undefined;
}

/** The worst findings first, as many as the block shows. */
export function topFindings(findings: SixtaFinding[]): SixtaFinding[] {
  return findings.toSorted((a, b) => rank[b.severity] - rank[a.severity]).slice(0, shownFindings);
}

/** Whole days since the finding was first seen, never negative. */
export function daysSince(firstSeen: string | undefined, now: Date): number | null {
  const at = firstSeen ? new Date(firstSeen) : null;
  if (!at || Number.isNaN(at.getTime())) {
    return null;
  }

  return Math.max(0, Math.floor((now.getTime() - at.getTime()) / day));
}

/** The latest read of the kind a finding came from. */
export function readOf(sixta: DatabaseSixta, finding: SixtaFinding): SixtaRead | undefined {
  return sixta.reads.find((item) => item.kind === finding.kind);
}

/** True for a diagnosis that Sixta answered without a full read. */
export function isExhaustedDiagnosis(finding: SixtaFinding, read: SixtaRead | undefined): boolean {
  return finding.kind === "alert" && read !== undefined && !read.synthesis;
}
