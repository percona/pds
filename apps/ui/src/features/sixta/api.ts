import { requestJson } from "@/lib/api";
import { databaseResourcePath } from "@/features/databases";
import type { DatabaseSixta, SixtaFinding, SixtaRead, SixtaSeverity } from "./types";

const severities = new Set<string>(["critical", "warning", "info"]);

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function optional(value: unknown): string | undefined {
  return typeof value === "string" && value !== "" ? value : undefined;
}

/** A word Sixta sent that the console has no icon for reads as the mildest one. */
function severity(value: unknown): SixtaSeverity {
  return severities.has(String(value)) ? (value as SixtaSeverity) : "info";
}

function finding(raw: Partial<Record<keyof SixtaFinding, unknown>>): SixtaFinding {
  return {
    id: text(raw.id),
    kind: text(raw.kind),
    title: text(raw.title),
    severity: severity(raw.severity),
    detail: text(raw.detail),
    recommendation: text(raw.recommendation),
    object: optional(raw.object),
    sql: optional(raw.sql),
    firstSeen: optional(raw.firstSeen),
    readAt: optional(raw.readAt),
  };
}

function read(raw: Partial<Record<keyof SixtaRead, unknown>>): SixtaRead {
  return {
    kind: text(raw.kind),
    engine: optional(raw.engine),
    severity: raw.severity ? severity(raw.severity) : undefined,
    findingCount: typeof raw.findingCount === "number" ? raw.findingCount : 0,
    readAt: optional(raw.readAt),
    report: text(raw.report),
    synthesis: raw.synthesis !== false,
    resumesAt: optional(raw.resumesAt),
    talkToSixtaUrl: optional(raw.talkToSixtaUrl),
  };
}

/**
 * Reads what Sixta last found on one database. The text comes from a third
 * party, so every field is coerced to the type the console renders and a
 * finding without a title is dropped.
 */
export async function fetchDatabaseSixta(
  databaseId: string,
  signal?: AbortSignal,
): Promise<DatabaseSixta> {
  const payload = await requestJson<{ findings?: unknown; reads?: unknown }>(
    `/api/databases/${databaseResourcePath(databaseId)}/sixta`,
    { signal },
  );

  return {
    findings: (Array.isArray(payload?.findings) ? payload.findings : [])
      .map((item) => finding(item ?? {}))
      .filter((item) => item.title !== ""),
    reads: (Array.isArray(payload?.reads) ? payload.reads : []).map((item) => read(item ?? {})),
  };
}
