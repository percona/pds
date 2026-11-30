import {
  ChevronRight,
  CircleAlert,
  Mail,
  Plus,
  SearchX,
  Server,
  User,
  UserPlus,
  Users,
} from "lucide-react";
import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { PageHeader } from "@/components/layout/page-header";
import { Button } from "@/components/ui/button";
import { Notice } from "@/components/ui/notice";
import { SectionCard, SectionEmpty } from "@/components/ui/section-card";
import { Skeleton } from "@/components/ui/skeleton";
import { useSession } from "@/features/auth";
import { StatusPill } from "@/features/databases";
import { environmentPill } from "@/features/environments";
import {
  DeleteTeamDialog,
  TeamNameDialog,
  teamPath,
  useActingTeam,
  useTeamDatabases,
  useTeamEnvironments,
  useTeams,
} from "@/features/teams";
import {
  InvitationList,
  InviteDialog,
  IssuedLinks,
  MemberList,
  useInvitations,
  useInviteOutcomes,
} from "@/features/users";

/** One Team: its users, the invites that land in it, and the environments it owns. */
export function TeamPage() {
  const name = useParams().name ?? "";
  const navigate = useNavigate();
  const teams = useTeams();
  const [inviting, setInviting] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const { outcomes, add, addIssued, dismiss } = useInviteOutcomes();
  const organization = useSession().data?.organization ?? "your organization";

  if (teams.isPending) {
    return (
      <div className="space-y-8" data-testid="team-loading">
        <Skeleton className="h-8 w-48" />
        <Skeleton className="h-32 w-full" />
        <Skeleton className="h-32 w-full" />
      </div>
    );
  }

  if (teams.error) {
    return (
      <Notice
        icon={<CircleAlert className="size-5 text-muted-foreground" strokeWidth={1.5} />}
        title="Teams could not be read"
        detail={teams.error.message}
        action={
          <Button variant="outline" loading={teams.isFetching} onClick={() => void teams.refetch()}>
            Try again
          </Button>
        }
      />
    );
  }

  const team = teams.data.find((item) => item.name === name);

  if (team === undefined) {
    return (
      <Notice
        icon={<SearchX className="size-5 text-muted-foreground" strokeWidth={1.5} />}
        title="No such Team"
        detail={`Nothing called ${name} is in ${organization}.`}
        action={
          <Button variant="outline" asChild>
            <Link to="/teams">View Teams</Link>
          </Button>
        }
      />
    );
  }

  const users = team.members.length;

  return (
    <div className="space-y-6">
      <PageHeader
        title={team.name}
        meta={<TeamFacts team={team.name} users={users} />}
        actions={
          <>
            <Button type="button" onClick={() => setInviting(true)}>
              <UserPlus className="size-4" strokeWidth={1.5} aria-hidden="true" />
              Invite to {team.name}
            </Button>
            <Button type="button" variant="outline" onClick={() => setRenaming(true)}>
              Rename
            </Button>
            <Button type="button" variant="outline" onClick={() => setDeleting(true)}>
              Delete
            </Button>
          </>
        }
      />

      <InviteDialog open={inviting} onOpenChange={setInviting} team={team.name} onSent={add} />
      <TeamNameDialog
        open={renaming}
        onOpenChange={setRenaming}
        team={team.name}
        onSaved={(renamed) => void navigate(teamPath(renamed), { replace: true })}
      />
      <DeleteTeamDialog
        team={team.name}
        open={deleting}
        onOpenChange={setDeleting}
        onDeleted={() => void navigate("/teams", { replace: true })}
      />

      <IssuedLinks outcomes={outcomes} onDismiss={dismiss} />

      <MemberList
        team={team.name}
        empty={
          <SectionEmpty
            icon={<Users className="size-5 text-muted-foreground" strokeWidth={1.5} />}
            title={`No users in ${team.name} yet`}
            detail="Invite someone into this Team, or move a user here from another Team."
            action={
              <Button type="button" onClick={() => setInviting(true)}>
                Invite to {team.name}
              </Button>
            }
          />
        }
      />

      <InvitationList team={team.name} onIssued={addIssued} />

      <TeamEnvironments team={team.name} />
    </div>
  );
}

/** The counts under a Team's name: its users, its environments and its pending invites. */
function TeamFacts({ team, users }: { team: string; users: number }) {
  const environments = useTeamEnvironments();
  const invitations = useInvitations();
  const owned = environments.data?.filter((environment) => environment.team === team).length;
  const pending = invitations.data?.filter((invitation) => invitation.team === team).length ?? 0;

  return (
    <>
      <span className="inline-flex items-center gap-1.5">
        <User className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
        <span className="font-mono">{users}</span> {users === 1 ? "user" : "users"}
      </span>
      {owned === undefined ? null : (
        <span className="inline-flex items-center gap-1.5">
          <Server className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
          <span className="font-mono">{owned}</span> {owned === 1 ? "environment" : "environments"}
        </span>
      )}
      {pending > 0 ? (
        <span className="inline-flex items-center gap-1.5">
          <Mail className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
          <span className="font-mono">{pending}</span> pending{" "}
          {pending === 1 ? "invite" : "invites"}
        </span>
      ) : null}
    </>
  );
}

function TeamEnvironments({ team }: { team: string }) {
  const environments = useTeamEnvironments();
  const databases = useTeamDatabases();
  const acting = useActingTeam();
  // The create page makes an environment in the Team the console acts in, or
  // asks which while every Team is shown, and an environment's page reads it
  // through that Team too. So both are offered only where they land here.
  const reachable = acting.allTeams || acting.team === team;
  const owned = environments.data?.filter((environment) => environment.team === team) ?? [];

  return (
    <SectionCard
      title="Environments"
      aside={
        reachable ? (
          <Button variant="outline" size="sm" asChild>
            <Link to="/environments/new">
              <Plus className="size-4" strokeWidth={1.5} aria-hidden="true" />
              Create an environment
            </Link>
          </Button>
        ) : null
      }
      footer="An environment stays with the Team it was connected for."
    >
      {reachable ? null : (
        <p className="border-b border-border px-5 py-3 text-sm text-muted-foreground">
          A new environment belongs to the Team the console acts in. Switch to {team} to create one
          here or open its environments.
        </p>
      )}

      {environments.isPending ? (
        <div className="space-y-3 px-5 py-4" data-testid="team-environments-loading">
          <Skeleton className="h-4 w-1/3" />
          <Skeleton className="h-4 w-1/4" />
        </div>
      ) : environments.error ? (
        <SectionEmpty
          icon={<CircleAlert className="size-5 text-muted-foreground" strokeWidth={1.5} />}
          title="Environments could not be read"
          detail={environments.error.message}
          action={
            <Button
              variant="outline"
              loading={environments.isFetching}
              onClick={() => void environments.refetch()}
            >
              Try again
            </Button>
          }
        />
      ) : owned.length === 0 ? (
        <SectionEmpty
          icon={<Server className="size-5 text-muted-foreground" strokeWidth={1.5} />}
          title="No environments yet"
          detail={`An environment belongs to the Team it is connected for. Create one for ${team} and its users can create databases on it.`}
        />
      ) : (
        <ul className="divide-y divide-border" aria-label={`Environments of ${team}`}>
          {owned.map((environment) => {
            const pill = environmentPill(environment);
            const count = databases.data?.filter(
              (database) => database.environment === environment.name,
            ).length;
            const row = (
              <>
                <span className="min-w-0 truncate font-mono text-sm font-medium">
                  {environment.name}
                </span>
                <span>
                  <StatusPill kind={pill.kind} label={pill.label} />
                </span>
                <span className="hidden text-xs text-muted-foreground sm:block">
                  {count === undefined ? null : (
                    <>
                      <span className="font-mono">{count}</span>{" "}
                      {count === 1 ? "database" : "databases"}
                    </>
                  )}
                </span>
                {reachable ? (
                  <ChevronRight
                    className="hidden size-4 text-muted-foreground sm:block"
                    strokeWidth={1.5}
                    aria-hidden="true"
                  />
                ) : (
                  <span />
                )}
              </>
            );
            const layout =
              "grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-2 px-5 py-4 sm:grid-cols-[minmax(0,2fr)_9rem_minmax(0,1fr)_auto]";

            return (
              <li key={environment.name}>
                {reachable ? (
                  <Link
                    to={`/environments/${encodeURIComponent(environment.name)}`}
                    className={`${layout} hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none`}
                  >
                    {row}
                  </Link>
                ) : (
                  <div className={layout}>{row}</div>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </SectionCard>
  );
}
