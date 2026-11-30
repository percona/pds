import { ArrowRightLeft, CircleAlert, Shield, UserMinus, Users } from "lucide-react";
import { useState, type ReactNode } from "react";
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
import { useSession } from "@/features/auth";
import { useMembers } from "../hooks/use-users";
import { initials } from "../initials";
import { roleLabel } from "../role-label";
import type { Member } from "../types";
import { ChangeRoleDialog, MoveMemberDialog, RemoveMemberDialog } from "./member-dialogs";

type MemberListProps = {
  /** Shows only this Team's Users, without a Team column. Every User when left out. */
  team?: string;
  /** What an empty Team shows instead of the default empty state. */
  empty?: ReactNode;
};

type Action = { kind: "move" | "role" | "remove"; member: Member };

/**
 * The Users of the Organization, with the Team and role each holds, and the
 * three things an admin does to a User.
 */
export function MemberList({ team, empty }: MemberListProps) {
  const { data, error, isPending, isFetching, refetch } = useMembers();
  const me = useSession().data?.user;
  const [action, setAction] = useState<Action | null>(null);

  const members =
    data === undefined || team === undefined ? data : data.filter((member) => member.team === team);
  const admins = members?.filter((member) => member.role === "admin").length ?? 0;
  const aside =
    members === undefined ? null : team === undefined ? (
      <>
        <span className="font-mono">{members.length}</span> people,{" "}
        <span className="font-mono">{admins}</span> {admins === 1 ? "admin" : "admins"}
      </>
    ) : (
      <>
        <span className="font-mono">{members.length}</span> in {team}
      </>
    );

  if (isPending || error || members === undefined || members.length === 0) {
    return (
      <SectionCard title="Users" aside={aside}>
        {isPending ? (
          <div className="divide-y divide-border" data-testid="member-list-loading">
            {[0, 1, 2].map((row) => (
              <div key={row} className="flex items-center gap-4 px-5 py-3">
                <Skeleton className="h-4 flex-1" />
                <Skeleton className="h-4 w-32" />
                <Skeleton className="h-4 w-16" />
              </div>
            ))}
          </div>
        ) : error ? (
          <SectionEmpty
            icon={<CircleAlert className="size-5 text-muted-foreground" strokeWidth={1.5} />}
            title="Users could not be read"
            detail={error.message}
            action={
              <Button variant="outline" loading={isFetching} onClick={() => void refetch()}>
                Try again
              </Button>
            }
          />
        ) : (
          (empty ?? (
            <SectionEmpty
              icon={<Users className="size-5 text-muted-foreground" strokeWidth={1.5} />}
              detail="Users show here once an invite is claimed."
            />
          ))
        )}
      </SectionCard>
    );
  }

  const close = (open: boolean) => {
    if (!open) {
      setAction(null);
    }
  };

  return (
    <>
      <SectionCard title="Users" aside={aside}>
        <Table data-testid="member-list">
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead>User</TableHead>
              <TableHead>Email</TableHead>
              {team === undefined ? <TableHead>Team</TableHead> : null}
              <TableHead>Role</TableHead>
              <TableHead className="w-32">
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {members.map((member) => (
              <TableRow key={member.id}>
                <TableCell>
                  <div className="flex min-w-0 items-center gap-2.5">
                    <span
                      aria-hidden="true"
                      className="grid size-7 shrink-0 place-items-center rounded-full bg-secondary text-xs font-semibold"
                    >
                      {initials(member.name)}
                    </span>
                    <div className="grid min-w-0">
                      <span className="truncate font-medium">{member.name}</span>
                      {member.name === me ? (
                        <span className="text-xs text-muted-foreground">You</span>
                      ) : null}
                    </div>
                  </div>
                </TableCell>
                <TableCell className="font-mono text-xs">
                  {member.email || "No email on file"}
                </TableCell>
                {team === undefined ? <TableCell>{member.team}</TableCell> : null}
                <TableCell>{roleLabel(member.role)}</TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={`Move ${member.name} to another Team`}
                      onClick={() => setAction({ kind: "move", member })}
                    >
                      <ArrowRightLeft className="size-4" strokeWidth={1.5} aria-hidden="true" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={`Change the role of ${member.name}`}
                      onClick={() => setAction({ kind: "role", member })}
                    >
                      <Shield className="size-4" strokeWidth={1.5} aria-hidden="true" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="icon"
                      aria-label={`Remove ${member.name}`}
                      onClick={() => setAction({ kind: "remove", member })}
                    >
                      <UserMinus className="size-4" strokeWidth={1.5} aria-hidden="true" />
                    </Button>
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </SectionCard>

      {action?.kind === "move" ? (
        <MoveMemberDialog member={action.member} open onOpenChange={close} />
      ) : null}
      {action?.kind === "role" ? (
        <ChangeRoleDialog member={action.member} open onOpenChange={close} />
      ) : null}
      {action?.kind === "remove" ? (
        <RemoveMemberDialog member={action.member} open onOpenChange={close} />
      ) : null}
    </>
  );
}
