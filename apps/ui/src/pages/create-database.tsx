import { LoaderCircle, SearchX, Unplug } from "lucide-react";
import { Link, useNavigate, useParams } from "react-router";
import { PageHeader } from "@/components/layout/page-header";
import { Button } from "@/components/ui/button";
import { Notice } from "@/components/ui/notice";
import { environmentRegion, useEnvironments } from "@/features/environments";
import {
  CreateDatabaseForm,
  createPageDescription,
  databaseHref,
  useCreateDatabase,
} from "@/features/databases";
import { useSupportAvailability } from "@/features/support";
import { useTeamToCreateIn } from "@/features/teams";
import { formatRelativeTime } from "@/lib/format";

/**
 * The create page. The form is offered once the destination environment is known.
 */
export function CreateDatabasePage() {
  const navigate = useNavigate();
  const { name: routeEnvironment } = useParams();
  const support = useSupportAvailability();
  const { environments, error: environmentsError, resolved } = useEnvironments();
  const environment = routeEnvironment
    ? environments.find((item) => item.name === routeEnvironment)
    : undefined;
  // The database runs on an environment of one Team, so while every Team is
  // shown the create goes to that Team and nothing is asked.
  const inTeam = useTeamToCreateIn(environment?.team);
  const create = useCreateDatabase(inTeam.team);
  const unknownEnvironment = Boolean(routeEnvironment && resolved && !environment);
  const unreachable = environment?.status === "unreachable";
  // An environment that has reported at least once can be written to while it is
  // offline: the create is a commit, and Flux applies it on reconnect. One that
  // has never reported is still being built, so nothing would pull the manifest
  // and the adapter refuses it too.
  const notYet =
    environment?.status === "pending" || Boolean(unreachable && !environment?.lastSeen);

  // A failed first read is an error. A later blip keeps the form, because the
  // last snapshot still names the environment the create is for.
  if (environmentsError && !resolved) {
    return (
      <div className="mx-auto w-full max-w-xl space-y-8">
        <PageHeader title="Create database" description="The environment list could not be read." />
        <p className="text-sm text-muted-foreground">{environmentsError.message}</p>
      </div>
    );
  }

  if (!resolved) {
    return (
      <div className="mx-auto w-full max-w-xl space-y-8">
        <PageHeader
          title="Create database"
          description={routeEnvironment ? createPageDescription(routeEnvironment) : undefined}
        />
      </div>
    );
  }

  if (!routeEnvironment || unknownEnvironment || !environment) {
    return (
      <div className="mx-auto w-full max-w-xl">
        <Notice
          icon={<SearchX className="size-5 text-muted-foreground" strokeWidth={1.5} />}
          title="No such environment"
          detail={`Nothing called ${routeEnvironment ?? ""} is connected to PDS.`}
          action={
            <Button variant="outline" asChild>
              <Link to="/environments">View environments</Link>
            </Button>
          }
        />
      </div>
    );
  }

  const header = (
    <PageHeader title="Create database" description={createPageDescription(routeEnvironment)} />
  );

  if (notYet) {
    return (
      <div className="mx-auto w-full max-w-xl space-y-8">
        {header}
        <Notice
          icon={<LoaderCircle className="size-5 text-muted-foreground" strokeWidth={1.5} />}
          title="Not available yet"
          detail={`You can create databases once ${routeEnvironment} has reported in.`}
          action={
            <Button variant="outline" asChild>
              <Link to={`/environments/${encodeURIComponent(routeEnvironment)}`}>
                Open environment
              </Link>
            </Button>
          }
        />
      </div>
    );
  }

  return (
    <div className="mx-auto w-full max-w-xl space-y-8">
      {header}

      {unreachable ? (
        <div
          role="status"
          className="flex items-start gap-3 rounded-lg border border-border bg-card px-4 py-3"
        >
          <Unplug className="mt-0.5 size-4 shrink-0 text-warning" strokeWidth={1.5} aria-hidden />
          <div className="space-y-0.5">
            <p className="text-sm font-medium">
              <span className="font-mono">{routeEnvironment}</span> is not reporting
            </p>
            <p className="text-sm text-muted-foreground">
              Last seen {formatRelativeTime(environment.lastSeen) ?? "a while ago"}. A database you
              create now is applied when it reconnects.
            </p>
          </div>
        </div>
      ) : null}

      <p className="text-sm text-muted-foreground">
        That environment is not checked before a create. If it is missing its database engine or its
        backup storage, the database stays in Creating rather than being refused here.
      </p>
      {inTeam.field}
      <CreateDatabaseForm
        submitting={create.isPending}
        error={create.error?.message ?? null}
        supportConnected={support.connected}
        supportPortalUrl={support.portalUrl}
        environment={routeEnvironment}
        region={environmentRegion(environment)}
        capacity={environment.capacity}
        onSubmit={(input) =>
          create.mutate(input, {
            onSuccess: (database) => void navigate(databaseHref(database.id)),
          })
        }
      />
    </div>
  );
}
