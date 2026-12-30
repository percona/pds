import { CircleCheck, FlaskConical, Stethoscope } from "lucide-react";
import { useId, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { AlertSeverityBadge } from "@/features/alerts";
import { useConnections } from "@/features/connections";
import { useFeature } from "@/features/flags";
import { formatRelativeTime, formatTimestamp } from "@/lib/format";
import { useNow } from "@/lib/use-now";
import {
  daysSince,
  isExhaustedDiagnosis,
  readOf,
  shownFindings,
  sortedFindings,
  topFindings,
} from "../findings";
import { useDatabaseSixta } from "../hooks/use-database-sixta";
import type { DatabaseSixta, SixtaFinding } from "../types";
import { ResumeLine } from "./resume-line";
import { SixtaPanel } from "./sixta-panel";

/** The engines Sixta reads. A database of any other engine has no block. */
const readEngines = new Set(["mysql", "postgresql"]);

/**
 * What Sixta noticed on one database, above its metrics. It is read-only for
 * everyone who can see the database. It shows nothing while the surface is off
 * and for an engine Sixta does not read, and it never shows an error: when a
 * look fails, the findings from the last good one stay.
 */
export function SixtaBlock({ databaseId, engine }: { databaseId: string; engine: string }) {
  const on = useFeature("sixta");

  return on && readEngines.has(engine) ? <Findings databaseId={databaseId} /> : null;
}

function Findings({ databaseId }: { databaseId: string }) {
  const headingId = useId();
  const now = useNow();
  const { data } = useDatabaseSixta(databaseId, true);
  const connections = useConnections();
  const [openId, setOpenId] = useState<string | undefined>(undefined);
  const [listOpen, setListOpen] = useState(false);

  if (!data) {
    return null;
  }

  const shown = topFindings(data.findings);
  const open = data.findings.find((item) => item.id === openId);
  const enabled =
    connections.data?.sixta?.state === "enabled" || connections.data?.sixta?.state === "paused";
  // An organization that never turned Sixta on has nothing to say about a
  // database that was never read, so the block stays out of its way.
  if (shown.length === 0 && !enabled && data.reads.length === 0) {
    return null;
  }

  return (
    <Card role="region" aria-labelledby={headingId} data-testid="sixta-block">
      <div className="flex flex-wrap items-center gap-2 border-b border-border px-4 py-3">
        <Stethoscope className="size-5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
        <h2 id={headingId} className="text-sm font-semibold">
          Sixta noticed
        </h2>
        <Badge variant="muted">
          <FlaskConical className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
          Technical preview
        </Badge>
      </div>
      {shown.length > 0 ? (
        <>
          <ul className="divide-y divide-border">
            {shown.map((finding) => (
              <FindingRow
                key={finding.id}
                finding={finding}
                data={data}
                now={now}
                onOpen={() => setOpenId(finding.id)}
              />
            ))}
          </ul>
          {data.findings.length > shownFindings ? (
            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border px-4 py-3">
              <p className="text-xs text-muted-foreground">
                Showing the <span className="font-mono">{shownFindings}</span> worst of{" "}
                <span className="font-mono">{data.findings.length}</span> findings.
              </p>
              <Button type="button" variant="outline" size="sm" onClick={() => setListOpen(true)}>
                See all {data.findings.length} findings
              </Button>
            </div>
          ) : null}
        </>
      ) : (
        <Quiet data={data} now={now} />
      )}
      <AllFindings
        open={listOpen}
        data={data}
        now={now}
        onClose={() => setListOpen(false)}
        onOpen={(id) => {
          setListOpen(false);
          setOpenId(id);
        }}
      />
      <SixtaPanel
        finding={open}
        read={open ? readOf(data, open) : undefined}
        onClose={() => setOpenId(undefined)}
      />
    </Card>
  );
}

/** Every finding of the database, the worst first, each with its own investigation. */
function AllFindings({
  open,
  data,
  now,
  onClose,
  onOpen,
}: {
  open: boolean;
  data: DatabaseSixta;
  now: Date;
  onClose: () => void;
  onOpen: (id: string) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(next) => (next ? undefined : onClose())}>
      <DialogContent
        className="top-2 right-2 bottom-2 left-2 w-auto max-w-none translate-x-0 translate-y-0 overflow-y-auto p-0 sm:left-auto sm:w-full sm:max-w-lg"
        data-testid="sixta-findings-list"
      >
        <DialogHeader className="px-4 pt-4 pr-12">
          <DialogTitle>All findings</DialogTitle>
          <DialogDescription>
            <span className="font-mono">{data.findings.length}</span> findings from Sixta's latest
            reads, the worst first.
          </DialogDescription>
        </DialogHeader>
        <ul className="divide-y divide-border border-t border-border">
          {sortedFindings(data.findings).map((finding) => (
            <FindingRow
              key={finding.id}
              finding={finding}
              data={data}
              now={now}
              onOpen={() => onOpen(finding.id)}
            />
          ))}
        </ul>
      </DialogContent>
    </Dialog>
  );
}

function FindingRow({
  finding,
  data,
  now,
  onOpen,
}: {
  finding: SixtaFinding;
  data: DatabaseSixta;
  now: Date;
  onOpen: () => void;
}) {
  const read = readOf(data, finding);
  const days = daysSince(finding.firstSeen, now);
  const updated = formatRelativeTime(finding.readAt, now);

  return (
    <li className="flex items-start justify-between gap-4 px-4 py-3">
      <div className="min-w-0 space-y-1.5">
        <div className="flex flex-wrap items-center gap-2">
          <AlertSeverityBadge severity={finding.severity} />
          <p className="text-sm font-medium">{finding.title}</p>
        </div>
        {finding.detail ? <p className="text-sm text-muted-foreground">{finding.detail}</p> : null}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
          {finding.object ? <span className="font-mono break-all">{finding.object}</span> : null}
          {days !== null ? (
            <span title={formatTimestamp(finding.firstSeen) ?? undefined}>
              {days === 0 ? (
                "New today"
              ) : (
                <>
                  Seen for <span className="font-mono">{days}</span> {days === 1 ? "day" : "days"}
                </>
              )}
            </span>
          ) : null}
          {updated ? (
            <span title={formatTimestamp(finding.readAt) ?? undefined}>
              Updated {updated.toLowerCase()}
            </span>
          ) : null}
        </div>
        {read && isExhaustedDiagnosis(finding, read) ? <ResumeLine read={read} /> : null}
      </div>
      <Button
        type="button"
        variant="outline"
        size="sm"
        className="shrink-0"
        aria-label={`See investigation: ${finding.title}`}
        onClick={onOpen}
      >
        See investigation
      </Button>
    </li>
  );
}

/** No findings: either Sixta has not read the database, or its last read found nothing to flag. */
function Quiet({ data, now }: { data: DatabaseSixta; now: Date }) {
  const last = data.reads
    .map((read) => read.readAt)
    .filter((at): at is string => at !== undefined)
    .toSorted()
    .at(-1);
  const when = formatRelativeTime(last, now);

  if (last) {
    return (
      <div className="flex items-start gap-2 px-4 py-4 text-sm text-muted-foreground">
        <CircleCheck className="mt-0.5 size-4 shrink-0" strokeWidth={1.5} aria-hidden="true" />
        <p>Sixta found nothing to flag at its last read{when ? `, ${when.toLowerCase()}` : ""}.</p>
      </div>
    );
  }

  return (
    <div className="flex items-start gap-2 px-4 py-4 text-sm text-muted-foreground">
      <Stethoscope className="mt-0.5 size-4 shrink-0" strokeWidth={1.5} aria-hidden="true" />
      <div className="space-y-1">
        <p>Sixta has not read this database yet.</p>
        <p className="text-xs">
          It reads a database when it is created, scaled or restored, once a day, and when an alert
          starts firing. What it finds appears here.
        </p>
      </div>
    </div>
  );
}
