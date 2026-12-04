import { Check, Copy, Eye, TriangleAlert } from "lucide-react";
import { useEffect, useRef } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { SectionCard } from "@/components/ui/section-card";
import type { InviteOutcome, IssuedInvitation } from "../types";

/** An invite outcome the page keeps until it is dismissed. */
export type ListedOutcome = InviteOutcome & { key: number };

type IssuedLinksProps = {
  outcomes: ListedOutcome[];
  onDismiss: () => void;
};

/**
 * Says what became of each address of an invite and shows each link. The
 * control plane keeps only a hash of a link, so this is the one chance to copy
 * it, and the links stay on the page until they are dismissed.
 */
export function IssuedLinks({ outcomes, onDismiss }: IssuedLinksProps) {
  const card = useRef<HTMLDivElement>(null);

  // The dialog that made the links has just closed, so focus lands on what it made.
  useEffect(() => {
    if (outcomes.length > 0) {
      card.current?.focus();
    }
  }, [outcomes]);

  if (outcomes.length === 0) {
    return null;
  }

  return (
    <SectionCard
      ref={card}
      tabIndex={-1}
      role="status"
      className="focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary"
      title={outcomes.length > 1 ? "Invite links" : "Invite link"}
      aside={
        <Button variant="ghost" size="sm" onClick={onDismiss}>
          Dismiss
        </Button>
      }
      footer="A link is shown once, because only a hash of it is kept. Resend an invite to get a new one."
    >
      <ul className="divide-y divide-border">
        {outcomes.map((outcome) =>
          outcome.kind === "issued" ? (
            <IssuedRow key={outcome.key} invitation={outcome.invitation} />
          ) : (
            <li key={outcome.key} className="flex items-start gap-2 px-5 py-4 text-sm">
              <TriangleAlert
                className="mt-0.5 size-4 shrink-0 text-warning"
                strokeWidth={1.5}
                aria-hidden="true"
              />
              <p className="min-w-0 flex-1">
                <span className="font-mono">{outcome.email || "Anyone with the link"}</span>.{" "}
                {outcome.reason}
              </p>
            </li>
          ),
        )}
      </ul>
    </SectionCard>
  );
}

function IssuedRow({ invitation }: { invitation: IssuedInvitation }) {
  const token = tokenOf(invitation.link);

  async function copy(): Promise<void> {
    try {
      await navigator.clipboard.writeText(invitation.link);
      toast.success("Link copied");
    } catch {
      toast.error("The browser blocked the copy. Select the link and copy it.");
    }
  }

  return (
    <li className="space-y-2 px-5 py-4">
      <p className="flex min-w-0 items-start gap-2 text-sm font-medium">
        <Check
          className="mt-0.5 size-4 shrink-0 text-success"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        {headline(invitation)}
      </p>
      <div className="relative rounded-md border border-border bg-secondary">
        <pre className="overflow-x-auto py-3 pr-12 pl-3.5 font-mono text-xs leading-relaxed">
          {invitation.link}
        </pre>
        <Button
          variant="ghost"
          size="icon"
          className="absolute top-1.5 right-1.5"
          aria-label="Copy invite link"
          onClick={() => void copy()}
        >
          <Copy className="size-4" strokeWidth={1.5} aria-hidden="true" />
        </Button>
      </div>
      {token === null ? null : (
        // The claim screen of this console, not the link's own host, so an
        // admin sees exactly what the person will see without leaving it.
        // Opening it only reads the link; it is spent when a password is set.
        <Button variant="outline" size="sm" asChild>
          <Link to={`/claim?token=${encodeURIComponent(token)}`} target="_blank" rel="noreferrer">
            <Eye className="size-4" strokeWidth={1.5} aria-hidden="true" />
            Open as the invited person
          </Link>
        </Button>
      )}
    </li>
  );
}

function tokenOf(link: string): string | null {
  try {
    return new URL(link).searchParams.get("token");
  } catch {
    return null;
  }
}

function headline({ email, emailed }: IssuedInvitation): string {
  if (email === undefined || email === "") {
    return "Invite created for anyone. Send them this link.";
  }

  return emailed
    ? `Invite sent to ${email}.`
    : `Invite created for ${email}. It was not emailed, so send them this link.`;
}
