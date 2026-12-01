import { CircleAlert, Clock, Link as LinkIcon, Mail, RefreshCw, Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { SectionCard, SectionEmpty } from "@/components/ui/section-card";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useNow } from "@/lib/use-now";
import { useInvitations, useResendInvitation } from "../hooks/use-users";
import { roleLabel } from "../role-label";
import type { Invitation, IssuedInvitation } from "../types";
import { RevokeInvitationDialog } from "./revoke-invitation-dialog";

const day = 24 * 60 * 60 * 1000;

type InvitationListProps = {
  onIssued: (invitation: IssuedInvitation) => void;
  /**
   * Shows only the invites into this Team, and nothing at all when there are
   * none. Every invite, with an empty state, when left out.
   */
  team?: string;
};

/** What is still waiting to be claimed, with resend and revoke on each row. */
export function InvitationList({ onIssued, team }: InvitationListProps) {
  const { data, error, isPending, isFetching, refetch } = useInvitations();
  const resend = useResendInvitation();
  const [revoking, setRevoking] = useState<Invitation | null>(null);
  const now = useNow();

  const pending =
    data === undefined || team === undefined
      ? data
      : data.filter((invitation) => invitation.team === team);

  if (team !== undefined && pending?.length === 0) {
    return null;
  }

  const aside =
    team !== undefined ? (
      `They land in ${team}`
    ) : pending === undefined ? null : (
      <>
        <span className="font-mono">{pending.length}</span> waiting
      </>
    );

  return (
    <SectionCard title="Pending invites" aside={aside}>
      {isPending ? (
        <div className="divide-y divide-border" data-testid="invitation-list-loading">
          {[0, 1].map((row) => (
            <div key={row} className="flex items-center gap-4 px-5 py-3">
              <Skeleton className="h-4 flex-1" />
              <Skeleton className="h-4 w-24" />
              <Skeleton className="h-4 w-16" />
            </div>
          ))}
        </div>
      ) : error ? (
        <SectionEmpty
          icon={<CircleAlert className="size-5 text-muted-foreground" strokeWidth={1.5} />}
          title="Invites could not be read"
          detail={error.message}
          action={
            <Button variant="outline" loading={isFetching} onClick={() => void refetch()}>
              Try again
            </Button>
          }
        />
      ) : pending === undefined || pending.length === 0 ? (
        <SectionEmpty
          icon={<Mail className="size-5 text-muted-foreground" strokeWidth={1.5} />}
          title="No pending invites"
          detail="Invites you send show here until they are claimed."
        />
      ) : (
        <Table data-testid="invitation-list">
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead>Invited</TableHead>
              <TableHead>Team</TableHead>
              <TableHead>Role</TableHead>
              <TableHead>Expires</TableHead>
              <TableHead className="w-24">
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {pending.map((invitation) => {
              const anyone = invitation.anyEmail || !invitation.email;
              const who = anyone ? "Anyone with the link" : (invitation.email ?? "");
              const expires = new Date(invitation.expiresAt);
              // Two days or less left is when a resend is worth doing.
              const soon = expires.getTime() - now.getTime() <= 2 * day;

              return (
                <TableRow key={invitation.id}>
                  <TableCell>
                    <span
                      className={
                        anyone
                          ? "inline-flex items-center gap-1.5"
                          : "inline-flex items-center gap-1.5 font-mono text-xs"
                      }
                    >
                      {anyone ? (
                        <LinkIcon
                          className="size-3.5 text-muted-foreground"
                          strokeWidth={1.5}
                          aria-hidden="true"
                        />
                      ) : null}
                      {who}
                    </span>
                  </TableCell>
                  <TableCell>{invitation.team}</TableCell>
                  <TableCell>{roleLabel(invitation.role)}</TableCell>
                  <TableCell>
                    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
                      {soon ? (
                        <Clock
                          className="size-3.5 text-warning"
                          strokeWidth={1.5}
                          aria-label="Expires soon"
                        />
                      ) : null}
                      <span className="font-mono text-xs">{expiryDate(expires)}</span>
                      <span className="text-xs text-muted-foreground">{dueIn(expires, now)}</span>
                    </span>
                  </TableCell>
                  <TableCell>
                    <div className="flex justify-end gap-1">
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Resend ${who}`}
                        disabled={resend.isPending && resend.variables === invitation.id}
                        onClick={() =>
                          resend.mutate(invitation.id, {
                            onSuccess: onIssued,
                            onError: (failure) => toast.error(failure.message),
                          })
                        }
                      >
                        <RefreshCw className="size-4" strokeWidth={1.5} aria-hidden="true" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={`Revoke ${who}`}
                        onClick={() => setRevoking(invitation)}
                      >
                        <Trash2 className="size-4" strokeWidth={1.5} aria-hidden="true" />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              );
            })}
          </TableBody>
        </Table>
      )}

      <RevokeInvitationDialog
        invitation={revoking}
        onOpenChange={(open) => !open && setRevoking(null)}
      />
    </SectionCard>
  );
}

function expiryDate(at: Date): string {
  return at.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

/** How far off an expiry is, in whole days. */
function dueIn(at: Date, now: Date): string {
  const days = Math.ceil((at.getTime() - now.getTime()) / day);
  if (days <= 0) {
    return "today";
  }

  return days === 1 ? "tomorrow" : `in ${days} days`;
}
