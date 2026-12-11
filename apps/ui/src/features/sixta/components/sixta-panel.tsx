import type { ReactNode } from "react";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { AlertSeverityBadge } from "@/features/alerts";
import { CommandBlock } from "@/features/environments";
import { formatRelativeTime, formatTimestamp } from "@/lib/format";
import { useNow } from "@/lib/use-now";
import { shownStatement } from "../findings";
import type { SixtaFinding, SixtaRead } from "../types";
import { Report } from "./report";

type SixtaPanelProps = {
  /** The finding to show. The panel is closed while this is undefined. */
  finding: SixtaFinding | undefined;
  /** The read the finding came from, which holds the written report. */
  read: SixtaRead | undefined;
  onClose: () => void;
};

/**
 * One finding in a panel beside the block: what Sixta noticed, what it
 * recommends, an index statement to copy when the finding is about an index,
 * and the full report of the read. It is read-only. Nothing in it runs.
 */
export function SixtaPanel({ finding, read, onClose }: SixtaPanelProps) {
  return (
    <Dialog open={finding !== undefined} onOpenChange={(open) => (open ? undefined : onClose())}>
      <DialogContent
        className="top-2 right-2 bottom-2 left-2 w-auto max-w-none translate-x-0 translate-y-0 overflow-y-auto sm:left-auto sm:w-full sm:max-w-lg"
        data-testid="sixta-panel"
      >
        {finding ? <PanelBody finding={finding} read={read} /> : null}
      </DialogContent>
    </Dialog>
  );
}

function PanelBody({ finding, read }: { finding: SixtaFinding; read: SixtaRead | undefined }) {
  const now = useNow();
  const statement = shownStatement(finding);
  const readAt = formatRelativeTime(read?.readAt ?? finding.readAt, now);

  return (
    <div className="space-y-6">
      <p className="text-sm font-semibold" aria-hidden="true">
        Sixta noticed
      </p>
      <DialogHeader className="pr-8 pb-0">
        <DialogTitle>{finding.title}</DialogTitle>
        <DialogDescription asChild>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <AlertSeverityBadge severity={finding.severity} />
            {finding.object ? (
              <span className="font-mono text-xs break-all">{finding.object}</span>
            ) : null}
            <span
              className="text-xs"
              title={formatTimestamp(read?.readAt ?? finding.readAt) ?? undefined}
            >
              {readAt ? `Updated ${readAt.toLowerCase()}` : "Not read yet"}
            </span>
          </div>
        </DialogDescription>
      </DialogHeader>

      {finding.detail ? (
        <Section title="What Sixta found">
          <p className="text-sm">{finding.detail}</p>
        </Section>
      ) : null}

      {finding.recommendation ? (
        <Section title="Recommendation">
          <p className="text-sm">{finding.recommendation}</p>
        </Section>
      ) : null}

      {statement ? (
        <Section title="Statement">
          <CommandBlock command={statement} label="Copy statement" copied="Statement copied" />
          <p className="text-xs text-muted-foreground">
            PDS does not run this statement. Review it, then run it yourself.
          </p>
        </Section>
      ) : null}

      <Section title="Full report">
        {read?.report ? (
          <Report markdown={read.report} />
        ) : (
          <p className="text-sm text-muted-foreground">Sixta wrote no report for this read.</p>
        )}
      </Section>
    </div>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="space-y-3">
      <h3 className="text-sm font-semibold">{title}</h3>
      {children}
    </section>
  );
}
