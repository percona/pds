import { useMutation, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  ChevronDown,
  ChevronRight,
  CircleAlert,
  CircleCheck,
  CircleDashed,
  CircleX,
  Loader,
  Unplug,
} from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { ContactSupportButton } from "@/features/support";
import { assetUrl } from "@/lib/base-path";
import { cn } from "@/lib/utils";
import { retryRun } from "./api";
import { environmentsKey } from "./environment-context";
import { ManagedDeleteDialog } from "./managed-delete-dialog";
import type { Environment, PhaseStatus, Provisioning } from "./types";

const phaseWords: Record<PhaseStatus, string> = {
  pending: "Waiting",
  running: "Running",
  waiting: "Paused",
  succeeded: "Done",
  failed: "Failed",
};

/** What each phase of a create does, in the order the control plane runs its steps. */
const phaseSteps: Record<string, string[]> = {
  "Creating network and Kubernetes cluster": [
    "Check that the region is enabled and the quotas allow it",
    "Create the network, the Kubernetes cluster and its worker nodes, and wait for AWS to finish",
    "Create the bucket for backups",
  ],
  "Connecting to the environment": [
    "Open the Kubernetes cluster's API to PDS only, for as long as a step needs it",
  ],
  "Installing PDS": [
    "Install the platform on the Kubernetes cluster",
    "Choose the PDS version it runs",
    "Give the Kubernetes cluster what it needs to report to PDS",
  ],
  Finishing: [
    "Close the Kubernetes cluster's API again",
    "Wait for the first report from the environment",
  ],
};

const deleteSteps = [
  "Delete the databases",
  "Delete the load balancers and volume claims",
  "Ask the environment to remove the IAM user its backups wrote as",
  "Close access, then delete the network and the Kubernetes cluster",
  "Remove what AWS left behind that carries the PDS tag, such as volumes, snapshots and network interfaces",
  "Delete the backup bucket and every backup in it",
  "Forget the environment in PDS",
];

const refusalWords: Record<string, string> = {
  quota: "A quota was reached",
  permission: "AWS refused an action",
  region_not_enabled: "A region is not enabled",
};

/** The runs that take over the environment's page until they finish. */
export function showsRunScreen(environment: Environment): boolean {
  const provisioning = environment.provisioning;

  return (
    environment.origin === "managed" &&
    provisioning !== undefined &&
    ["create", "rebuild", "delete"].includes(provisioning.run.kind) &&
    provisioning.progress !== "ready" &&
    provisioning.progress !== "cancelled"
  );
}

function PhaseIcon({ status }: { status: PhaseStatus }) {
  const common = { strokeWidth: 1.5, "aria-hidden": true } as const;
  if (status === "succeeded") {
    return <CircleCheck {...common} className="size-4 shrink-0 text-success" />;
  }
  if (status === "failed") {
    return <CircleX {...common} className="size-4 shrink-0 text-destructive" />;
  }
  if (status === "running") {
    return <Loader {...common} className="size-4 shrink-0 animate-soft-pulse text-primary" />;
  }
  if (status === "waiting") {
    return <CircleAlert {...common} className="size-4 shrink-0 text-warning" />;
  }

  return <CircleDashed {...common} className="size-4 shrink-0 text-muted-foreground" />;
}

type RunScreenProps = {
  environment: Environment & { provisioning: Provisioning };
  /** The AWS account by alias or ID. */
  account: string;
  accountUnreachable: boolean;
};

/**
 * A managed environment while PDS creates, rebuilds or deletes it: the run
 * phase by phase, what AWS refused when it stops, and what to do next. The
 * environment's tabs come back once the run is done.
 */
export function RunScreen({ environment, account, accountUnreachable }: RunScreenProps) {
  const queryClient = useQueryClient();
  const [deleting, setDeleting] = useState(false);
  const provisioning = environment.provisioning;
  const name = environment.name;
  const kind = provisioning.run.kind;
  const deleteRun = kind === "delete";
  const stopped = provisioning.progress === "failed" || provisioning.progress === "blocked";
  const paused = provisioning.progress === "waiting";
  const failure = provisioning.failure;
  const verb = deleteRun ? "delete" : kind === "rebuild" ? "rebuild" : "create";
  const doing = deleteRun ? "Deleting" : kind === "rebuild" ? "Rebuilding" : "Creating";
  const retry = useMutation({
    mutationFn: () => retryRun(name, provisioning.run.id),
    onSuccess: async () => {
      toast.success("Retrying the step that failed");
      await queryClient.invalidateQueries({ queryKey: environmentsKey });
    },
    onError: (error: Error) => toast.error(error.message),
  });

  return (
    <div className="max-w-xl space-y-6" data-testid="run-screen">
      <header className="flex items-start gap-3">
        {stopped ? (
          <CircleX
            className="mt-1 size-5 shrink-0 text-destructive"
            strokeWidth={1.5}
            aria-hidden="true"
          />
        ) : (
          <img
            src={assetUrl("percona-mark.svg")}
            alt=""
            className="mt-1 size-5 shrink-0 animate-soft-pulse"
          />
        )}
        <div className="min-w-0 space-y-1">
          <h1 className="text-2xl font-semibold tracking-tight break-words">
            {stopped ? `Could not ${verb} ` : `${doing} `}
            <span className="font-mono">{name}</span>
          </h1>
          <p className="text-sm text-muted-foreground">
            In AWS account <span className="font-mono">{account}</span>
            {environment.region ? (
              <>
                , region <span className="font-mono">{environment.region}</span>
              </>
            ) : null}
          </p>
          {stopped ? null : (
            <p className="text-sm text-muted-foreground">
              You can leave this page. The run goes on without it.
            </p>
          )}
        </div>
      </header>

      {deleteRun ? (
        <Card className="space-y-3 px-5 py-5">
          {stopped ? null : (
            <p className="text-sm">Deleting the environment and what PDS built in AWS.</p>
          )}
          <Steps summary="What deleting does, in order" steps={deleteSteps} />
        </Card>
      ) : (
        <Card className="overflow-hidden">
          <ul
            aria-label={`${doing === "Rebuilding" ? "Rebuild" : "Create"} progress`}
            className="divide-y divide-border"
          >
            {provisioning.phases.map((phase, index) => (
              <PhaseRow key={phase.name} index={index} name={phase.name} status={phase.status} />
            ))}
          </ul>
        </Card>
      )}

      {paused ? (
        <div
          role="status"
          className="flex flex-wrap items-start gap-3 rounded-lg border border-warning/40 bg-warning/10 px-4 py-3"
        >
          <Unplug
            className="mt-0.5 size-4 shrink-0 text-warning"
            strokeWidth={1.5}
            aria-hidden="true"
          />
          <div className="min-w-0 flex-1 space-y-0.5">
            <p className="text-sm font-medium">Waiting for the AWS connection</p>
            <p className="text-sm text-muted-foreground">
              PDS cannot use AWS account <span className="font-mono">{account}</span> right now. The
              run goes on by itself when it works again.
            </p>
          </div>
          {environment.connectionId ? (
            <Button asChild variant="outline" size="sm">
              <Link
                to={`/environments?fix=${encodeURIComponent(environment.connectionId)}#aws-accounts`}
              >
                Fix the AWS account
              </Link>
            </Button>
          ) : null}
        </div>
      ) : null}

      {stopped && failure ? (
        <div className="space-y-3">
          <div
            role="alert"
            className="flex items-start gap-3 rounded-lg border border-destructive/40 bg-destructive/10 px-4 py-3"
          >
            <CircleAlert
              className="mt-0.5 size-4 shrink-0 text-destructive"
              strokeWidth={1.5}
              aria-hidden="true"
            />
            <div className="min-w-0 space-y-3">
              <p className="text-sm font-medium">{failure.sentence}</p>
              {failure.refusal ? (
                <dl className="grid gap-x-6 gap-y-1 text-sm sm:grid-cols-[max-content_1fr]">
                  <dt className="text-muted-foreground">What AWS refused</dt>
                  <dd>{refusalWords[failure.refusal.reason] ?? failure.refusal.reason}</dd>
                  {failure.refusal.service ? (
                    <>
                      <dt className="text-muted-foreground">AWS service</dt>
                      <dd className="font-mono">{failure.refusal.service}</dd>
                    </>
                  ) : null}
                  {failure.refusal.item ? (
                    <>
                      <dt className="text-muted-foreground">
                        {failure.refusal.reason === "quota" ? "Quota" : "Action"}
                      </dt>
                      <dd className="font-mono">{failure.refusal.item}</dd>
                    </>
                  ) : null}
                  {failure.refusal.region ? (
                    <>
                      <dt className="text-muted-foreground">Region</dt>
                      <dd className="font-mono">{failure.refusal.region}</dd>
                    </>
                  ) : null}
                </dl>
              ) : null}
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {failure.action === "retry" ? (
              <Button type="button" loading={retry.isPending} onClick={() => retry.mutate()}>
                {retry.isPending ? "Retrying..." : "Retry"}
              </Button>
            ) : null}
            <ContactSupportButton
              variant="ghost"
              subject={`${deleteRun ? "Delete blocked" : "Cannot create environment"} ${name}`}
              environment={name}
              errorMessage={failure.sentence}
            />
            {deleteRun ? null : (
              <Button type="button" variant="ghost" onClick={() => setDeleting(true)}>
                Delete environment
              </Button>
            )}
          </div>
          {failure.action === "retry" ? (
            <p className="text-xs text-muted-foreground">
              {deleteRun
                ? "Retry looks again for what is still in your AWS account."
                : "Retry runs only the step that failed. Nothing before it runs again."}
            </p>
          ) : null}
        </div>
      ) : null}

      {!deleteRun && !stopped ? (
        <p className="text-xs text-muted-foreground">
          A step that fails for a passing reason, such as AWS asking PDS to slow down, tries again
          by itself up to five times. A refusal from AWS stops the run until you fix it and retry.
        </p>
      ) : null}

      {deleteRun ? null : (
        <ManagedDeleteDialog
          environment={name}
          size={environment}
          account={account}
          accountUnreachable={accountUnreachable}
          open={deleting}
          onOpenChange={setDeleting}
        />
      )}
    </div>
  );
}

function PhaseRow({ index, name, status }: { index: number; name: string; status: PhaseStatus }) {
  const [open, setOpen] = useState(false);
  const steps = phaseSteps[name];
  const label = (
    <>
      <PhaseIcon status={status} />
      <span className="text-sm">{name}</span>
      <span className="text-xs text-muted-foreground">{phaseWords[status]}</span>
    </>
  );

  if (!steps) {
    return (
      <li data-testid={`run-phase-${index}`} className="flex items-center gap-2 px-4 py-3">
        {label}
      </li>
    );
  }

  return (
    <li data-testid={`run-phase-${index}`}>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((current) => !current)}
        className="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-accent focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary"
      >
        {label}
        <span className="ml-auto text-muted-foreground">
          {open ? (
            <ChevronDown className="size-4" strokeWidth={1.5} aria-hidden="true" />
          ) : (
            <ChevronRight className="size-4" strokeWidth={1.5} aria-hidden="true" />
          )}
        </span>
      </button>
      {open ? <StepList steps={steps} className="px-4 pb-3.5 pl-11" /> : null}
    </li>
  );
}

function Steps({ summary, steps }: { summary: string; steps: string[] }) {
  return (
    <details className="group">
      <summary className="flex cursor-pointer list-none items-center gap-1.5 rounded-md text-sm font-medium focus-visible:outline-2 focus-visible:outline-primary [&::-webkit-details-marker]:hidden">
        <ChevronRight
          className="size-4 shrink-0 group-open:rotate-90"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        {summary}
      </summary>
      <StepList steps={steps} className="pt-2" />
    </details>
  );
}

function StepList({ steps, className }: { steps: string[]; className?: string }) {
  return (
    <ul className={cn("space-y-1.5", className)}>
      {steps.map((step) => (
        <li key={step} className="flex items-start gap-2 text-sm text-muted-foreground">
          <Check className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
          <span>{step}</span>
        </li>
      ))}
    </ul>
  );
}
