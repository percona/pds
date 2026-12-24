import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Activity,
  CircleAlert,
  CircleArrowUp,
  Cloud,
  Database as DatabaseIcon,
  LoaderCircle,
  Plus,
  Shield,
  Unplug,
} from "lucide-react";
import { useMemo, useState } from "react";
import type { ReactNode } from "react";
import type { LucideIcon } from "lucide-react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";
import { PageHeader } from "@/components/layout/page-header";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  EnvironmentBanner,
  EnvironmentNote,
  environmentCutAlerts,
  summarizeAlerts,
  useAlerts,
} from "@/features/alerts";
import {
  DisconnectDialog,
  LifecyclePanel,
  LostPanel,
  ManagedDeleteDialog,
  MonitoringPanel,
  RunScreen,
  UnreachableBanner,
  UnreachableEmpty,
  awsCleanupPath,
  LocalBadge,
  localCleanupPath,
  disconnectEnvironment,
  environmentPill,
  environmentsKey,
  joiningEnvironment,
  lifecycleNotes,
  nodeGroupLabel,
  operableEnvironment,
  showsRunScreen,
  updatePath,
  useEnvironments,
  type Environment,
} from "@/features/environments";
import { useIsAdmin } from "@/features/auth";
import {
  AccountStatePill,
  accountName,
  useAwsAccounts,
  type AwsAccount,
} from "@/features/aws-accounts";
import { Badge } from "@/components/ui/badge";
import { SupportAccessPanel, SupportAccessStatus } from "@/features/support-access";
import { useFeature } from "@/features/flags";
import { DatabaseList, StatusPill, engineChoicePhrase, useDatabases } from "@/features/databases";
import { useDatabasesCpu } from "@/features/monitoring";
import { TeamLabel } from "@/features/teams";
import { formatRelativeTime, formatTimestamp } from "@/lib/format";

type EnvironmentTab = "databases" | "monitoring" | "support" | "updates" | "settings";

/** One environment: its databases, monitoring, support access, updates and settings. */
export function DatabasesPage() {
  const { name: routeEnvironment } = useParams();
  const [params, setParams] = useSearchParams();
  const { data, error, isPending, isFetching, refetch } = useDatabases(routeEnvironment);
  const { environments, error: environmentsError, resolved } = useEnvironments();
  const environment = routeEnvironment
    ? environments.find((item) => item.name === routeEnvironment)
    : undefined;
  const unknownEnvironment = Boolean(routeEnvironment && resolved && !environment);

  // Only a running database has a CPU line to draw, and asking for the rest
  // would spend an adapter call per row on a pending badge. The hook stays
  // above the returns so a pending environment read and a resolved one declare
  // the same hooks.
  const cpuSeries = useDatabasesCpu(
    (data ?? []).filter((database) => database.status === "ready").map((database) => database.id),
  );

  // The list shares the sidebar's alerts query, so a quiet read costs no
  // extra request. A failed read shows no mark rather than a wrong one, and
  // says so below, because rows with no mark would read as healthy.
  const { data: alertReport, error: alertsError } = useAlerts();
  const alerts = useMemo(() => summarizeAlerts(alertReport?.alerts ?? []), [alertReport]);
  const alertEnvironment = alertReport?.environments.find((item) => item.name === routeEnvironment);
  const unreachable = environment?.status === "unreachable";
  const managed = environment?.origin === "managed";
  const joining = environment ? joiningEnvironment(environment) : false;
  const supportAccessOn = useFeature("support-access");
  const isAdmin = useIsAdmin();
  const accounts = useAwsAccounts().data ?? [];
  const account = accounts.find((candidate) => candidate.id === environment?.connectionId);
  const [disconnecting, setDisconnecting] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const local = environment?.local === true;
  const cleanup = local
    ? localCleanupPath(environment.name, environment.namespace)
    : awsCleanupPath(environment?.name ?? "", environment?.namespace);
  const disconnect = useMutation({
    mutationFn: () => disconnectEnvironment(environment?.name ?? ""),
    onSuccess: async () => {
      toast.success(`${environment?.name ?? "Environment"} disconnected`, {
        action: {
          label: local ? "View removal steps" : "View delete command",
          onClick: () => void navigate(cleanup),
        },
      });
      await queryClient.invalidateQueries({ queryKey: environmentsKey });
      void navigate("/environments");
    },
    onError: (disconnectError: Error) => toast.error(disconnectError.message),
  });

  // A failed first read is an error. A later blip keeps the last list, the same
  // way the environments page does, so a poll that misses does not blank the rows.
  if (environmentsError && !resolved) {
    return <EnvironmentReadFailed detail={environmentsError.message} />;
  }

  if (!resolved) {
    return <ListSkeleton />;
  }

  if (!routeEnvironment || unknownEnvironment) {
    return <NoSuchEnvironment name={routeEnvironment ?? ""} />;
  }

  if (!environment) {
    return <NoSuchEnvironment name={routeEnvironment} />;
  }

  const accountLabel = account ? accountName(account) : (environment.connectionId ?? "");

  // A create, rebuild or delete takes over the page until it is done.
  if (showsRunScreen(environment) && environment.provisioning) {
    return (
      <RunScreen
        environment={{ ...environment, provisioning: environment.provisioning }}
        account={accountLabel}
        accountUnreachable={account?.state === "unreachable"}
      />
    );
  }

  // Monitoring and support access need a running environment: a joined one that
  // has reported, or a managed one PDS finished building. Until then their tabs
  // say so. Support access opens no window on a managed environment.
  const operable = operableEnvironment(environment);
  const lost = managed && environment.state === "lost";
  const available: EnvironmentTab[] = [
    "databases",
    "monitoring",
    ...(supportAccessOn && !managed ? (["support"] as const) : []),
    ...(managed ? (["updates"] as const) : []),
    "settings",
  ];
  const notes = managed && !lost ? lifecycleNotes(environment.lifecycle) : [];
  const updateAvailable = notes.some((note) => note.kind === "update");
  const upgrading =
    managed && environment.provisioning?.progress === "in_progress" && !showsRunScreen(environment)
      ? environment.provisioning.run.kind
      : undefined;
  const asked = params.get("tab");
  const tab = available.find((value) => value === asked) ?? "databases";

  function chooseTab(value: string) {
    setParams(
      (current) => {
        const next = new URLSearchParams(current);
        if (value === "databases") {
          next.delete("tab");
        } else {
          next.set("tab", value);
        }

        return next;
      },
      { replace: true },
    );
  }

  // A database needs a running environment to land on. An offline joined
  // environment that has reported before accepts the commit and applies it on
  // reconnect.
  const createDisabled = joining || (managed && !operable && environment.state !== "degraded");
  const createTo = `/environments/${routeEnvironment}/new`;

  return (
    <div className="space-y-6">
      <PageHeader
        title={routeEnvironment}
        monoTitle
        meta={<EnvironmentFacts environment={environment} accountLabel={accountLabel} />}
        actions={
          createDisabled ? (
            <Button disabled>
              <Plus strokeWidth={1.5} aria-hidden="true" />
              Create database
            </Button>
          ) : (
            <Button asChild>
              <Link to={createTo}>
                <Plus strokeWidth={1.5} aria-hidden="true" />
                Create database
              </Link>
            </Button>
          )
        }
      />

      {lost && environment.lifecycle ? (
        <LostPanel
          environment={environment.name}
          lifecycle={environment.lifecycle}
          size={environment}
          onRemove={() => setDeleting(true)}
        />
      ) : null}

      {managed && account?.state === "unreachable" ? (
        <AccountUnreachable account={account} />
      ) : null}

      {upgrading ? (
        <Notice
          icon={
            <LoaderCircle
              className="mt-0.5 size-4 shrink-0 animate-spin text-muted-foreground"
              strokeWidth={1.5}
              aria-hidden="true"
            />
          }
          title={
            upgrading === "upgrade_pds"
              ? "Upgrading PDS"
              : upgrading === "upgrade_kubernetes"
                ? "Updating the environment"
                : "Working"
          }
          detail="The run finishes by itself."
        />
      ) : null}

      {managed && environment.state === "ready" && updateAvailable && tab !== "updates" ? (
        <Notice
          icon={
            <CircleArrowUp
              className="mt-0.5 size-4 shrink-0 text-primary"
              strokeWidth={1.5}
              aria-hidden="true"
            />
          }
          title="An update is available for this environment."
          action={
            <Button type="button" variant="outline" size="sm" onClick={() => chooseTab("updates")}>
              Review updates
            </Button>
          }
        />
      ) : null}

      {joining ? (
        <Notice
          icon={
            <LoaderCircle
              className="mt-0.5 size-4 shrink-0 animate-spin text-muted-foreground"
              strokeWidth={1.5}
              aria-hidden="true"
            />
          }
          title="Joining"
          detail="The environment has not reported yet. The join command may still be running. This page fills in once it reports."
        />
      ) : unreachable && !managed ? (
        <UnreachableBanner
          name={environment.name}
          lastSeen={formatRelativeTime(environment.lastSeen) ?? undefined}
        />
      ) : null}

      {/* The unreachable banner already says the environment is not reporting, which is all a stale one adds. An off one still owes the setup action. */}
      {alertEnvironment &&
      alertEnvironment.state !== "live" &&
      !(unreachable && alertEnvironment.state === "stale") ? (
        <EnvironmentBanner environment={alertEnvironment} />
      ) : null}

      <Tabs value={tab} onValueChange={chooseTab}>
        <div className="overflow-x-auto">
          <TabsList aria-label="Environment sections" className="w-max min-w-full">
            <TabsTrigger value="databases">
              Databases
              {data ? <TabCount count={data.length} /> : null}
            </TabsTrigger>
            <TabsTrigger value="monitoring">Monitoring</TabsTrigger>
            {available.includes("support") ? (
              <TabsTrigger value="support">Support access</TabsTrigger>
            ) : null}
            {available.includes("updates") ? (
              <TabsTrigger value="updates">
                Updates
                {notes.length > 0 ? <TabCount count={notes.length} /> : null}
              </TabsTrigger>
            ) : null}
            <TabsTrigger value="settings">Settings</TabsTrigger>
          </TabsList>
        </div>
        <TabsContent value="databases" className="space-y-6">
          {alertsError && !alertReport ? (
            <EnvironmentNote
              role="status"
              note="Alerts could not be read. The list shows no alert marks until they can be."
            />
          ) : null}

          {alertEnvironment?.note && environmentCutAlerts(alertEnvironment) ? (
            <EnvironmentNote note={alertEnvironment.note} />
          ) : null}

          {isPending ? <ListSkeleton /> : null}

          {error ? (
            <Card className="flex flex-col items-center gap-3 px-6 py-12 text-center">
              <CircleAlert
                className="size-5 text-muted-foreground"
                strokeWidth={1.5}
                aria-hidden="true"
              />
              <div className="space-y-1">
                <p className="text-sm font-medium">Databases could not be read</p>
                <p className="text-sm text-muted-foreground">{error.message}</p>
              </div>
              <Button variant="outline" loading={isFetching} onClick={() => void refetch()}>
                Try again
              </Button>
            </Card>
          ) : null}

          {!isPending && !error && unreachable && (!data || data.length === 0) ? (
            <UnreachableEmpty />
          ) : null}

          {data && data.length === 0 && !unreachable ? (
            <EmptyState
              icon={DatabaseIcon}
              title="No databases yet"
              detail={
                <>
                  Create the first {engineChoicePhrase} database on{" "}
                  <span className="font-mono">{routeEnvironment}</span>.
                </>
              }
              action={
                <Button asChild>
                  <Link to={createTo}>Create database</Link>
                </Button>
              }
            />
          ) : null}

          {joining && data && data.length === 0 ? (
            <EmptyState
              icon={LoaderCircle}
              title="Waiting for the first report"
              detail="You can create databases once the environment has joined."
            />
          ) : null}

          {data && data.length > 0 ? (
            <DatabaseList
              databases={data}
              cpuSeries={cpuSeries}
              alerts={alerts}
              scheduleEnabled={!unreachable || Boolean(environment.lastSeen)}
            />
          ) : null}
        </TabsContent>
        <TabsContent value="monitoring">
          {operable ? (
            <MonitoringPanel environment={routeEnvironment} />
          ) : (
            <EmptyState
              icon={Activity}
              title="Not available yet"
              detail={
                managed
                  ? "Monitoring starts once PDS has built the environment and it reports in."
                  : "Monitoring starts once the environment has joined."
              }
            />
          )}
        </TabsContent>
        {available.includes("support") ? (
          <TabsContent value="support" className="space-y-4">
            {operable ? (
              <>
                {environment.supportAccess ? (
                  <SupportAccessStatus summary={environment.supportAccess} />
                ) : null}
                <SupportAccessPanel environment={routeEnvironment} canChange={isAdmin} />
              </>
            ) : (
              <EmptyState
                icon={Shield}
                title="Not available yet"
                detail="Support access opens once the environment has joined."
              />
            )}
          </TabsContent>
        ) : null}
        {available.includes("updates") ? (
          <TabsContent value="updates">
            {lost ? (
              <EmptyState
                icon={CircleAlert}
                title="Updates are not available"
                detail="This environment's infrastructure is missing. Rebuild it to bring it back."
              />
            ) : environment.lifecycle && operable ? (
              <LifecyclePanel environment={routeEnvironment} lifecycle={environment.lifecycle} />
            ) : (
              <EmptyState
                icon={CircleArrowUp}
                title="Nothing to update yet"
                detail="Updates appear once the environment has reported in."
              />
            )}
          </TabsContent>
        ) : null}
        <TabsContent value="settings">
          <Card className="divide-y divide-border">
            {managed ? (
              <SettingsSection
                title="AWS account"
                description={
                  <>
                    PDS built <span className="font-mono">{routeEnvironment}</span> in AWS account{" "}
                    <span className="font-mono">{accountLabel}</span>
                    {environment.region ? (
                      <>
                        , region <span className="font-mono">{environment.region}</span>
                      </>
                    ) : null}
                    . {account ? <AccountStatePill state={account.state} /> : null}
                  </>
                }
                action={
                  <Button asChild variant="outline">
                    <Link to="/environments#aws-accounts">View AWS accounts</Link>
                  </Button>
                }
              />
            ) : null}
            {!managed && !joining ? (
              <SettingsSection
                title="Update"
                description={
                  <>
                    Shows the command that updates what PDS runs on the Kubernetes cluster behind{" "}
                    <span className="font-mono">{routeEnvironment}</span>.
                  </>
                }
                action={
                  <Button asChild variant="outline">
                    <Link to={updatePath(routeEnvironment, environment.team)}>Update</Link>
                  </Button>
                }
              />
            ) : null}
            <SettingsSection
              title="Team"
              description={
                <>
                  Members of{" "}
                  <span className="font-medium text-foreground">
                    {environment.team ?? "your Team"}
                  </span>{" "}
                  manage this environment and its databases.
                </>
              }
            />
            {managed ? (
              <SettingsSection
                title={lost ? "Remove from PDS only" : "Delete"}
                description={
                  lost ? (
                    "Forgets the environment and deletes nothing in AWS. What is left there keeps billing until you delete it."
                  ) : (
                    <>
                      Deletes <span className="font-mono">{routeEnvironment}</span>, its databases,
                      and the network, the Kubernetes cluster and its{" "}
                      <span className="font-mono">{nodeGroupLabel(environment)}</span> worker nodes
                      PDS built for it, including the backup bucket and every backup in it. There is
                      no undo.
                    </>
                  )
                }
                action={
                  <Button type="button" variant="destructive" onClick={() => setDeleting(true)}>
                    {lost ? "Remove from PDS only" : "Delete environment"}
                  </Button>
                }
              />
            ) : (
              <SettingsSection
                title="Disconnect"
                description={`Removes the environment from PDS and revokes its token. The Kubernetes cluster and its databases keep running${local ? "." : ", and nothing in AWS is deleted."}`}
                action={
                  <Button type="button" variant="outline" onClick={() => setDisconnecting(true)}>
                    Disconnect
                  </Button>
                }
              />
            )}
          </Card>
        </TabsContent>
      </Tabs>
      {!managed ? (
        <DisconnectDialog
          name={routeEnvironment}
          namespace={environment.namespace}
          local={local}
          open={disconnecting}
          pending={disconnect.isPending}
          onOpenChange={setDisconnecting}
          onConfirm={() => disconnect.mutate()}
        />
      ) : null}
      {managed ? (
        <ManagedDeleteDialog
          environment={environment.name}
          size={environment}
          account={accountLabel}
          accountUnreachable={account?.state === "unreachable"}
          lost={lost}
          open={deleting}
          onOpenChange={setDeleting}
        />
      ) : null}
    </div>
  );
}

/** Status, Team, last report and, for a managed environment, where PDS built it. */
function EnvironmentFacts({
  environment,
  accountLabel,
}: {
  environment: Environment;
  accountLabel: string;
}) {
  const pill = environmentPill(environment);
  const lastSeen = formatRelativeTime(environment.lastSeen);

  return (
    <>
      <StatusPill kind={pill.kind} label={pill.label} />
      {environment.team ? <TeamLabel name={environment.team} /> : null}
      {environment.local ? <LocalBadge label="Local Kubernetes cluster" /> : null}
      <span
        className="flex items-center gap-1.5"
        title={formatTimestamp(environment.lastSeen) ?? undefined}
      >
        <Activity className="size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
        {lastSeen ? `Last seen ${lastSeen}` : "No report yet"}
      </span>
      {environment.origin === "managed" ? (
        <span className="flex items-center gap-1.5">
          <Cloud className="size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
          <span>
            Managed by PDS in AWS account <span className="font-mono">{accountLabel}</span>
            {environment.region ? (
              <>
                , <span className="font-mono">{environment.region}</span>
              </>
            ) : null}
          </span>
        </span>
      ) : null}
    </>
  );
}

function AccountUnreachable({ account }: { account: AwsAccount }) {
  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-border bg-card px-4 py-3 text-sm"
    >
      <Unplug className="size-4 shrink-0 text-warning" strokeWidth={1.5} aria-hidden="true" />
      <p className="min-w-0 flex-1">
        PDS cannot reach AWS account <span className="font-mono">{accountName(account)}</span>.
      </p>
      <Button asChild variant="outline" size="sm">
        <Link to={`/environments?fix=${encodeURIComponent(account.id)}#aws-accounts`}>
          Fix the AWS account
        </Link>
      </Button>
    </div>
  );
}

function TabCount({ count }: { count: number }) {
  return (
    <Badge variant="muted" aria-hidden="true" className="ml-1.5 px-1.5 py-0 font-mono">
      {count}
    </Badge>
  );
}

/** A banner across the page: what is going on, and at most one thing to do. */
function Notice({
  icon,
  title,
  detail,
  action,
}: {
  icon: ReactNode;
  title: string;
  detail?: string;
  action?: ReactNode;
}) {
  return (
    <div
      role="status"
      className="flex flex-wrap items-start gap-3 rounded-lg border border-border bg-card px-4 py-3"
    >
      {icon}
      <div className="min-w-0 flex-1 space-y-0.5">
        <p className="text-sm font-medium">{title}</p>
        {detail ? <p className="text-sm text-muted-foreground">{detail}</p> : null}
      </div>
      {action}
    </div>
  );
}

function EmptyState({
  icon: Icon,
  title,
  detail,
  action,
}: {
  icon: LucideIcon;
  title: string;
  detail: ReactNode;
  action?: ReactNode;
}) {
  return (
    <Card className="flex flex-col items-center gap-3 px-6 py-12 text-center">
      <Icon className="size-5 text-muted-foreground" strokeWidth={1.5} aria-hidden="true" />
      <div className="space-y-1">
        <p className="text-sm font-medium">{title}</p>
        <p className="max-w-[52ch] text-sm text-muted-foreground">{detail}</p>
      </div>
      {action}
    </Card>
  );
}

function SettingsSection({
  title,
  description,
  action,
}: {
  title: string;
  description: ReactNode;
  action?: ReactNode;
}) {
  return (
    <section className="grid gap-4 px-5 py-5 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center">
      <div className="space-y-1">
        <h2 className="text-base font-semibold">{title}</h2>
        <p className="text-sm text-muted-foreground">{description}</p>
      </div>
      {action ? <div>{action}</div> : null}
    </section>
  );
}

function EnvironmentReadFailed({ detail }: { detail: string }) {
  return (
    <div className="space-y-6">
      <PageHeader title="Databases" description="The environment list could not be read." />
      <Card className="flex flex-col items-center gap-3 px-6 py-12 text-center">
        <CircleAlert className="size-5 text-destructive" strokeWidth={1.5} aria-hidden="true" />
        <div className="space-y-1">
          <p className="text-sm font-medium">The environment list could not be read</p>
          <p className="text-sm text-muted-foreground">{detail}</p>
        </div>
      </Card>
    </div>
  );
}

export function NoSuchEnvironment({ name }: { name: string }) {
  return (
    <div className="space-y-6">
      <PageHeader title="Databases" description="This environment is not on the list." />
      <Card className="flex flex-col items-center gap-3 px-6 py-12 text-center">
        <CircleAlert
          className="size-5 text-muted-foreground"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        <div className="space-y-1">
          <p className="text-sm font-medium">
            No environment named <span className="font-mono">{name}</span>
          </p>
          <p className="text-sm text-muted-foreground">
            It may have been removed, or the link may be out of date.
          </p>
        </div>
        <Button asChild>
          <Link to="/environments">See the environments</Link>
        </Button>
      </Card>
    </div>
  );
}

function ListSkeleton() {
  return (
    <Card data-testid="databases-loading" className="overflow-hidden">
      <ul className="divide-y divide-border">
        {[0, 1, 2].map((row) => (
          <li
            key={row}
            className="grid grid-cols-[minmax(0,2fr)_minmax(0,1fr)_minmax(0,1fr)_auto] items-center gap-4 px-5 py-4"
          >
            <div className="space-y-2">
              <Skeleton className="h-4 w-40" />
              <Skeleton className="h-3 w-20" />
            </div>
            <Skeleton className="h-5 w-32 rounded-full" />
            <Skeleton className="h-4 w-24" />
            <Skeleton className="h-10 w-24" />
          </li>
        ))}
      </ul>
    </Card>
  );
}
