import { Clock, ExternalLink } from "lucide-react";
import { formatDate } from "@/lib/format";
import { safeLink } from "@/lib/safe-link";
import type { SixtaRead } from "../types";

/**
 * The one line a diagnosis carries when Sixta had no full reads left: when
 * they resume, and Sixta's own link to ask for more. The link is followed only
 * when it is https. PDS never says what a read costs.
 */
export function ResumeLine({ read }: { read: SixtaRead }) {
  const resumes = formatDate(read.resumesAt);
  const link = safeLink(read.talkToSixtaUrl);

  return (
    <p className="flex items-start gap-2 text-sm text-muted-foreground">
      <Clock className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
      <span>
        {resumes ? (
          <>
            Full reads resume on <span className="font-mono">{resumes}</span>.
          </>
        ) : (
          "Full reads resume when the allowance resets."
        )}
        {link ? (
          <>
            {" "}
            <a
              href={link}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 rounded-md font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
            >
              Talk to Sixta
              <ExternalLink className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
            </a>
          </>
        ) : null}
      </span>
    </p>
  );
}
