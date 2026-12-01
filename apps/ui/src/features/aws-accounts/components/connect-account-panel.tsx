import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  ChevronRight,
  CircleAlert,
  CircleCheck,
  CircleDashed,
  CircleX,
  ExternalLink,
  Loader,
} from "lucide-react";
import { useEffect, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { CommandBlock, fetchConnectGuide } from "@/features/environments";
import { cancelAwsConnectCommand, issueAwsConnectCommand } from "../api";
import { awsAccountsKey, useAwsAccount, useAwsConnectStatus } from "../hooks";
import { connectProgress, type ConnectPhaseStatus } from "../progress";
import { allRegions, awsRegions } from "../regions";
import type { AwsAccount, AwsConnectCommand } from "../types";

const cloudShellUrl = "https://console.aws.amazon.com/cloudshell/home";

/** The region the control plane names when the person has not chosen one yet. */
const fallbackRegion = "us-west-2";

type ConnectAccountPanelProps = {
  /** Called once, when the command has connected the account and PDS can use it. */
  onConnected?: (account: AwsAccount) => void;
  /** How often the panel asks the control plane what the command reported. */
  pollMs?: number;
  /** The Team the account is for, when it is not the one the console acts in. */
  team?: string;
};

/**
 * One command connects an AWS account, and this panel follows it. The command
 * finds the account itself, so nothing here asks for an account ID.
 */
export function ConnectAccountPanel({
  onConnected,
  pollMs = 3000,
  team,
}: ConnectAccountPanelProps) {
  const queryClient = useQueryClient();
  const guide = useQuery({
    queryKey: ["environments", "connect-guide"],
    queryFn: ({ signal }) => fetchConnectGuide(signal),
  });
  const defaultRegion = guide.data?.clusterRegion?.trim() || fallbackRegion;
  const [scope, setScope] = useState<"selected" | "all">("selected");
  const [picked, setPicked] = useState<string[] | null>(null);
  const regions = picked ?? [defaultRegion];
  const choices = awsRegions.includes(defaultRegion) ? awsRegions : [defaultRegion, ...awsRegions];
  const [issued, setIssued] = useState<{ command: AwsConnectCommand; since: Date } | null>(null);

  const issue = useMutation({
    mutationFn: () => issueAwsConnectCommand(scope === "all" ? [allRegions] : regions, team),
    onSuccess: (command) => setIssued({ command, since: new Date() }),
  });
  const cancel = useMutation({
    mutationFn: (id: string) => cancelAwsConnectCommand(id),
    onSuccess: () => {
      setIssued(null);
      issue.reset();
    },
  });

  const status = useAwsConnectStatus(issued?.command.id, pollMs);
  const one = useAwsAccount(status.data?.connectionId, pollMs);
  const account = one.data;
  const expired = status.data?.state === "expired";
  const progress = connectProgress(account, issued?.since ?? new Date());
  const existing =
    account !== undefined &&
    issued !== null &&
    Date.parse(account.createdAt) < issued.since.getTime() - 30_000;

  const connectedId = progress.done ? account?.id : undefined;
  useEffect(() => {
    if (connectedId !== undefined && account) {
      void queryClient.invalidateQueries({ queryKey: awsAccountsKey });
      onConnected?.(account);
    }
    // The account object changes on every poll. The id is what says it finished.
  }, [connectedId]);

  const regionsInvalid = scope === "selected" && regions.length === 0;

  return (
    <div className="space-y-4">
      {issued === null ? (
        <div className="space-y-4">
          <p className="text-sm text-muted-foreground">
            One command in your AWS account connects it here. It finds the account by itself, so you
            do not type an account ID. Run it again at any time to repair or update the connection.
          </p>
          <fieldset className="space-y-3">
            <legend className="text-sm font-medium">Regions</legend>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name="region-scope"
                className="size-4 accent-primary"
                checked={scope === "selected"}
                onChange={() => setScope("selected")}
              />
              Selected regions
            </label>
            {scope === "selected" ? (
              <div className="space-y-2 pl-6">
                <p className="text-sm text-muted-foreground">
                  Environments can be built only in the regions you choose.
                </p>
                <div className="grid max-h-56 grid-cols-2 gap-x-4 gap-y-1 overflow-y-auto sm:grid-cols-3">
                  {choices.map((region) => (
                    <label key={region} className="flex items-center gap-2 font-mono text-sm">
                      <input
                        type="checkbox"
                        className="size-4 accent-primary"
                        checked={regions.includes(region)}
                        onChange={(event) =>
                          setPicked(
                            event.target.checked
                              ? [...regions, region]
                              : regions.filter((chosen) => chosen !== region),
                          )
                        }
                      />
                      {region}
                    </label>
                  ))}
                </div>
                {regionsInvalid ? (
                  <p className="text-sm text-destructive">Choose at least one region.</p>
                ) : null}
              </div>
            ) : null}
            <label className="flex items-center gap-2 text-sm">
              <input
                type="radio"
                name="region-scope"
                className="size-4 accent-primary"
                checked={scope === "all"}
                onChange={() => setScope("all")}
              />
              All regions
            </label>
            {scope === "all" ? (
              <p className="pl-6 text-sm text-muted-foreground">
                PDS can build environments in any region of this AWS account.
              </p>
            ) : null}
          </fieldset>
          <Button
            type="button"
            disabled={regionsInvalid || issue.isPending}
            loading={issue.isPending}
            onClick={() => issue.mutate()}
          >
            {issue.isPending ? "Creating..." : "Create command"}
          </Button>
          {issue.error ? <p className="text-sm text-destructive">{issue.error.message}</p> : null}
        </div>
      ) : (
        <div className="space-y-4">
          <p className="text-sm text-muted-foreground">
            Run this command in AWS CloudShell, or in any terminal where the aws command is signed
            in as someone who can create IAM roles.
          </p>
          <CommandBlock command={issued.command.command} />
          <div className="flex flex-wrap items-center gap-2">
            <Button asChild variant="outline">
              <a href={cloudShellUrl} target="_blank" rel="noopener noreferrer">
                <ExternalLink strokeWidth={1.5} aria-hidden="true" />
                Open CloudShell
              </a>
            </Button>
            {!progress.done ? (
              <Button
                type="button"
                variant="ghost"
                loading={cancel.isPending}
                onClick={() => cancel.mutate(issued.command.id)}
              >
                Cancel command
              </Button>
            ) : null}
          </div>
          <p className="text-sm text-muted-foreground">
            The command contains a secret that works for one hour and for this Team only. Treat it
            like a password.
          </p>
          {cancel.error ? <p className="text-sm text-destructive">{cancel.error.message}</p> : null}

          <ol className="space-y-2" aria-label="Connect progress">
            {progress.phases.map((phase) => (
              <li key={phase.name} className="flex items-center gap-2 text-sm">
                <PhaseIcon status={phase.status} />
                <span>{phase.name}</span>
                <span className="text-xs text-muted-foreground">{phaseWords[phase.status]}</span>
              </li>
            ))}
          </ol>

          {existing && !progress.done ? (
            <p className="text-sm text-muted-foreground">
              This AWS account is already connected. The command updates its connection instead of
              adding a second one.
            </p>
          ) : null}
          {progress.failed ? (
            <Problem>
              A step failed and nothing more was created. If your user cannot create IAM roles, run
              the command again as an administrator. The command carries on from where it stopped.
            </Problem>
          ) : null}
          {expired && !progress.done ? (
            <Problem>
              The command expired before it connected an account. Cancel it and create a new one.
            </Problem>
          ) : null}
          {progress.stopped && !expired ? (
            <Problem>
              The command stopped reporting. If the terminal closed, run the command again. It waits
              for the roles it started and carries on.
            </Problem>
          ) : null}
          {progress.done && account ? (
            <p className="flex items-center gap-2 text-sm font-medium">
              <CircleCheck className="size-4 text-success" strokeWidth={1.5} aria-hidden="true" />
              {`AWS account ${account.alias ?? account.accountId} is connected.`}
            </p>
          ) : null}
        </div>
      )}

      <WhatItAdds />
    </div>
  );
}

const phaseWords: Record<ConnectPhaseStatus, string> = {
  pending: "Waiting",
  running: "Running",
  succeeded: "Done",
  failed: "Failed",
};

function PhaseIcon({ status }: { status: ConnectPhaseStatus }) {
  const common = { className: "size-4", strokeWidth: 1.5, "aria-hidden": true } as const;
  if (status === "succeeded") {
    return <CircleCheck {...common} className="size-4 text-success" />;
  }
  if (status === "failed") {
    return <CircleX {...common} className="size-4 text-destructive" />;
  }
  if (status === "running") {
    return <Loader {...common} className="size-4 animate-soft-pulse text-muted-foreground" />;
  }

  return <CircleDashed {...common} className="size-4 text-muted-foreground" />;
}

function Problem({ children }: { children: string }) {
  return (
    <div
      role="alert"
      className="flex items-start gap-2 rounded-lg border border-destructive px-4 py-3 text-sm"
    >
      <CircleAlert
        className="mt-0.5 size-4 shrink-0 text-destructive"
        strokeWidth={1.5}
        aria-hidden="true"
      />
      <span>{children}</span>
    </div>
  );
}

/** What the command puts in the account, so a person can judge it before running it. */
function WhatItAdds() {
  return (
    <details className="group rounded-lg border border-border">
      <summary className="flex cursor-pointer list-none items-center gap-1.5 rounded-lg px-4 py-3 text-sm font-medium focus-visible:outline-2 focus-visible:outline-primary [&::-webkit-details-marker]:hidden">
        <ChevronRight
          className="size-4 shrink-0 group-open:rotate-90"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        What it adds to the account
      </summary>
      <div className="space-y-3 px-4 pb-4 text-sm text-muted-foreground">
        <ul className="space-y-1.5">
          {addedThings.map((thing, index) => (
            <li key={index} className="flex items-start gap-2">
              <Check className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
              <span>{thing}</span>
            </li>
          ))}
        </ul>
        <p>
          Another Team can connect the same AWS account. It gets its own roles, and neither Team can
          use the other&apos;s environments.
        </p>
        <p className="flex flex-wrap gap-4">
          <a
            className="rounded-md font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
            href="/api/internal/cloud-connection/connect.sh"
            target="_blank"
            rel="noopener noreferrer"
          >
            View the script
          </a>
          <a
            className="rounded-md font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
            href="/api/internal/cloud-connection/template.yaml"
            target="_blank"
            rel="noopener noreferrer"
          >
            View the template
          </a>
        </p>
      </div>
    </details>
  );
}

/** What the template creates, in the order it lists the resources. */
const addedThings: ReactNode[] = [
  "One stack, with termination protection on. PDS can never change or delete it. Delete it yourself, after the environments, to disconnect.",
  <>
    The role PDS assumes. Only PDS can assume it, with a secret only PDS holds. It works only in the
    regions you choose and reaches only resources tagged{" "}
    <span className="font-mono">percona.com/pds</span>. It starts and removes the stacks of
    environments through the service role, opens and closes access to the Kubernetes clusters it
    built, and reads what it needs to check quotas and regions.
  </>,
  "The service role CloudFormation uses to build an environment: the network, the EKS cluster and its worker nodes, and the roles they run as. It can create, change and remove only what carries the PDS tag, and manage the backup buckets named for this account.",
  "Four roles for the Kubernetes cluster: one for the Kubernetes cluster itself, one for its worker nodes, its storage volumes, and the agent. The agent makes one IAM user for backups, limited to the backup buckets of this account.",
];
