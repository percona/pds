import { CircleCheck, CircleDashed, MessageSquare, TriangleAlert } from "lucide-react";
import { useEffect, useId, useState } from "react";
import { useSearchParams } from "react-router";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { useSession } from "@/features/auth";
import { formatTimestamp } from "@/lib/format";
import { visit } from "@/lib/visit";
import {
  useDisconnectSlack,
  useSlackConnection,
  useStartSlackInstall,
} from "../hooks/use-slack-connection";
import { defaultOrigin } from "@/features/agents";
import { TeamChannels } from "./team-channels";
import type { SlackConnectionStatus, SlackInstallResult, SlackUnavailableReason } from "../types";

const hostedReason = "Contact Percona support.";

const dataHandlingUrl = `${defaultOrigin}/slack-data-handling/`;

/** What a self-hosted admin does about each reason Add to Slack is missing. */
const selfHostedReasons: Record<SlackUnavailableReason, string> = {
  not_configured:
    "This control plane has no Slack app yet. Create one from the app manifest and add its client id, client secret and signing secret, as the deployment guide describes.",
  off: "Slack is turned off on this control plane. The deployment guide says how to turn it on.",
};

const failures: Record<Exclude<SlackInstallResult, "connected">, string> = {
  not_saved: "The Slack connection was not saved. Start again from the console.",
  taken:
    "This Slack workspace is already connected to another organization. Disconnect it there first.",
};

function installResult(value: string | null): SlackInstallResult | null {
  return value === "connected" || value === "not_saved" || value === "taken" ? value : null;
}

/**
 * The organization's Slack connection: Add to Slack when it can be offered,
 * why not when it cannot, and the connected workspace with Disconnect. The
 * tab is for admins, so nothing here checks a role. A token never reaches the
 * console.
 */
export function SlackConnection({ selfHosted = true }: { selfHosted?: boolean }) {
  const { data, error, isPending } = useSlackConnection();
  const [params, setParams] = useSearchParams();
  const result = installResult(params.get("slack"));

  // The result rides in the address once. Clearing it keeps a reload from
  // repeating the toast.
  useEffect(() => {
    if (result === "connected") {
      toast.success("Slack connected");
    }
    if (result) {
      setParams(
        (current) => {
          const next = new URLSearchParams(current);
          next.delete("slack");

          return next;
        },
        { replace: true },
      );
    }
  }, [result, setParams]);

  const [failure, setFailure] = useState<string | null>(null);
  useEffect(() => {
    if (result && result !== "connected") {
      setFailure(failures[result]);
    }
  }, [result]);

  if (isPending) {
    return <Skeleton className="h-40 w-full max-w-2xl" data-testid="slack-skeleton" />;
  }
  if (error) {
    return (
      <Card className="max-w-2xl px-5 py-6" data-testid="slack-error">
        <p className="text-sm text-muted-foreground">{error.message}</p>
      </Card>
    );
  }

  return (
    <div className="max-w-2xl space-y-4">
      {failure ? (
        <p role="alert" className="text-sm text-destructive">
          {failure}
        </p>
      ) : null}
      <SlackCard status={data} selfHosted={selfHosted} onStart={() => setFailure(null)} />
      {data.connected ? <TeamChannels /> : null}
    </div>
  );
}

function SlackCard({
  status,
  selfHosted,
  onStart,
}: {
  status: SlackConnectionStatus;
  selfHosted: boolean;
  onStart: () => void;
}) {
  const headingId = useId();
  const [disconnecting, setDisconnecting] = useState(false);
  const start = useStartSlackInstall();

  return (
    <Card
      role="region"
      aria-labelledby={headingId}
      className="flex flex-col gap-4 p-5"
      data-testid="slack-connection"
    >
      <div className="flex items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2">
          <MessageSquare className="size-5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
          <h2 id={headingId} className="truncate text-sm font-semibold">
            Slack workspace
          </h2>
        </div>
        {status.connected ? (
          <Badge variant="success">
            <CircleCheck className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
            Connected
          </Badge>
        ) : (
          <Badge variant="outline">
            <CircleDashed className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
            Not connected
          </Badge>
        )}
      </div>

      {status.connected ? (
        <>
          {status.broken ? (
            <div
              role="alert"
              className="flex items-center justify-between gap-3 rounded-md border border-warning/40 p-3 text-sm"
            >
              <p className="flex items-center gap-2">
                <TriangleAlert
                  className="size-4 shrink-0 text-warning"
                  strokeWidth={1.5}
                  aria-hidden="true"
                />
                Slack stopped responding to PDS. Reconnect Slack.
              </p>
              <Button
                type="button"
                size="sm"
                loading={start.isPending}
                onClick={() => {
                  onStart();
                  start.mutate(undefined, { onSuccess: (url) => visit(url) });
                }}
              >
                Reconnect
              </Button>
            </div>
          ) : null}
          {start.error ? (
            <p role="alert" className="text-sm text-destructive">
              {start.error.message}
            </p>
          ) : null}
          <WorkspaceFacts status={status} />
          <div>
            <Button type="button" variant="ghost" size="sm" onClick={() => setDisconnecting(true)}>
              Disconnect
            </Button>
          </div>
          <DisconnectDialog
            workspace={status.workspaceName ?? "the workspace"}
            open={disconnecting}
            onOpenChange={setDisconnecting}
          />
        </>
      ) : status.available ? (
        <>
          <p className="text-sm text-muted-foreground">
            Connect the Slack workspace your organization works in. Slack asks you to allow PDS,
            then returns you here.
          </p>
          <p className="text-sm text-muted-foreground">
            Your messages go to your own model provider and key and are kept for 24 hours. Read{" "}
            <a
              href={dataHandlingUrl}
              target="_blank"
              rel="noreferrer"
              className="font-medium text-primary underline underline-offset-4"
            >
              PDS for Slack: data handling
            </a>
            .
          </p>
          {start.error ? (
            <p role="alert" className="text-sm text-destructive">
              {start.error.message}
            </p>
          ) : null}
          <div>
            <Button
              type="button"
              loading={start.isPending}
              onClick={() => {
                onStart();
                start.mutate(undefined, { onSuccess: (url) => visit(url) });
              }}
            >
              Add to Slack
            </Button>
          </div>
        </>
      ) : (
        <p className="text-sm text-muted-foreground">
          {selfHosted && status.reason ? selfHostedReasons[status.reason] : hostedReason}
        </p>
      )}
    </Card>
  );
}

function WorkspaceFacts({ status }: { status: SlackConnectionStatus }) {
  const when = formatTimestamp(status.installedAt);

  return (
    <dl className="space-y-1.5 text-sm">
      <div className="flex gap-2">
        <dt className="w-28 shrink-0 text-muted-foreground">Workspace</dt>
        <dd className="font-medium">{status.workspaceName}</dd>
      </div>
      {status.installedBy ? (
        <div className="flex gap-2">
          <dt className="w-28 shrink-0 text-muted-foreground">Connected by</dt>
          <dd>
            {status.installedBy}
            {when ? (
              <span className="font-mono text-xs text-muted-foreground"> on {when}</span>
            ) : null}
          </dd>
        </div>
      ) : null}
    </dl>
  );
}

function DisconnectDialog({
  workspace,
  open,
  onOpenChange,
}: {
  workspace: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const disconnect = useDisconnectSlack();
  const organization = useSession().data?.organization ?? "your organization";

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent onEscapeKeyDown={(event) => event.preventDefault()}>
        <DialogHeader>
          <DialogTitle>Disconnect Slack</DialogTitle>
          <DialogDescription>
            PDS revokes its access to {workspace} in Slack and forgets the connection for everyone
            in {organization}. An admin can add it again.
          </DialogDescription>
        </DialogHeader>
        {disconnect.error ? (
          <p role="alert" className="text-sm text-destructive">
            {disconnect.error.message}
          </p>
        ) : null}
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            loading={disconnect.isPending}
            onClick={() =>
              disconnect.mutate(undefined, {
                onSuccess: () => {
                  toast.success("Slack disconnected");
                  onOpenChange(false);
                },
              })
            }
          >
            Disconnect
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
