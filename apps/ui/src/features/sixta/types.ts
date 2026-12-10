/** The words Sixta rates a finding with, as the console knows them. */
export type SixtaSeverity = "critical" | "warning" | "info";

/** One thing Sixta noticed on a database. */
export type SixtaFinding = {
  id: string;
  /** The read it came from: health, digest or alert. */
  kind: string;
  title: string;
  severity: SixtaSeverity;
  detail: string;
  recommendation: string;
  /** The table, index or setting the finding is about. */
  object?: string;
  /** What Sixta sent as a statement. Only an index statement is ever shown. */
  sql?: string;
  firstSeen?: string;
  readAt?: string;
};

/** The latest read of one kind, with its written report. */
export type SixtaRead = {
  kind: string;
  engine?: string;
  severity?: SixtaSeverity;
  findingCount: number;
  readAt?: string;
  /** Markdown from a third party. It is rendered as text, never as HTML. */
  report: string;
  /** False when Sixta had no full reads left for this read. */
  synthesis: boolean;
  resumesAt?: string;
  talkToSixtaUrl?: string;
};

export type DatabaseSixta = {
  findings: SixtaFinding[];
  reads: SixtaRead[];
};
