import type { DatabaseSixta, SixtaFinding, SixtaRead } from "./types";

/** How many findings the block shows. The rest are in the list of all findings. */
export const shownFindings = 3;

const rank = { critical: 3, warning: 2, info: 1 } as const;

const day = 24 * 60 * 60 * 1000;

/** The longest statement the console shows. Longer text is not an index statement worth reading. */
const maxStatementLength = 2000;

/** One CREATE [UNIQUE] INDEX or DROP INDEX statement, with something after the keywords. */
const indexStatement = /^(?:create\s+(?:unique\s+)?index|drop\s+index)\s+\S/i;

/**
 * Anything that can hide or change what a pasted line does: control characters,
 * format characters (bidirectional controls, zero-width and joiner characters),
 * line and paragraph separators, and every space except the plain one.
 */
const unsafeCharacter = /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]|(?! )\p{Zs}/u;

/**
 * True for exactly one CREATE [UNIQUE] INDEX or DROP INDEX statement, with at
 * most one trailing semicolon. The text is copied and run by the reader in a
 * SQL client, so it is held to what a client cannot read as anything else: no
 * second statement, no backslash (psql runs a shell command after one), no
 * comment, no line break, no control, bidirectional or zero-width character,
 * and no more than 2000 characters. A setting change fails: PDS manages
 * settings through the operator, and nothing here runs a statement.
 */
export function isIndexStatement(sql: string | undefined): boolean {
  const text = sql?.trim();
  if (!text || text.length > maxStatementLength || unsafeCharacter.test(text)) {
    return false;
  }
  const body = text.endsWith(";") ? text.slice(0, -1) : text;

  return !/[\\;]|--|\/\*/.test(body) && indexStatement.test(body);
}

/** The statement to show for a finding, or undefined when it has none to show. */
export function shownStatement(finding: SixtaFinding): string | undefined {
  return isIndexStatement(finding.sql) ? finding.sql?.trim() : undefined;
}

/** Every finding, the worst first. */
export function sortedFindings(findings: SixtaFinding[]): SixtaFinding[] {
  return findings.toSorted((a, b) => rank[b.severity] - rank[a.severity]);
}

/** The worst findings first, as many as the block shows. */
export function topFindings(findings: SixtaFinding[]): SixtaFinding[] {
  return sortedFindings(findings).slice(0, shownFindings);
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
