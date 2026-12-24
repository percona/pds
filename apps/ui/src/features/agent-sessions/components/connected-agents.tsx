import { Bot, CircleAlert } from "lucide-react";
import { useId } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Notice } from "@/components/ui/notice";
import { Skeleton } from "@/components/ui/skeleton";
import { accessLabels } from "@/features/organization-ai";
import { formatRelativeTime, formatTimestamp } from "@/lib/format";
import { useNow } from "@/lib/use-now";
import { useAgentSessions, useRevokeAgentSession } from "../hooks/use-agent-sessions";
import type { AgentSession } from "../types";

/**
 * Where the agent runs, as far as the control plane can tell. A name is the
 * app's own claim; the address it proved is what can be checked, so that is
 * what the row leads with.
 */
function where(agent: AgentSession): { text: string; mono: boolean } {
  if (agent.kind === "local") {
    return { text: "Built into this control plane", mono: false };
  }
  if (agent.kind === "slack") {
    return { text: `Workspace ${agent.chatWorkspace}, Slack user ${agent.chatUser}`, mono: false };
  }

  return agent.host
    ? { text: agent.host, mono: true }
    : { text: "No address to check", mono: false };
}

/** The per-agent grants beyond the access level, which a sign in may or may not include. */
function grants(agent: AgentSession): string {
  return [
    accessLabels[agent.access] ?? agent.access,
    agent.passwords ? "fetches database passwords" : "",
    agent.sqlWrites ? "changes data with SQL" : "",
  ]
    .filter((part) => part !== "")
    .join(", ");
}

function AgentRow({ agent, now }: { agent: AgentSession; now: Date }) {
  const revoke = useRevokeAgentSession();
  const place = where(agent);
  const signedIn = formatRelativeTime(agent.createdAt, now);
  const owner = agent.mine ? "" : ` for ${agent.member}`;

  return (
    <li className="flex items-center gap-3 px-4 py-3">
      <Bot className="size-5 shrink-0 text-muted-foreground" strokeWidth={1.5} aria-hidden="true" />
      <div className="min-w-0 flex-1 space-y-0.5">
        <p className="text-sm font-medium">{agent.name}</p>
        <p className="text-xs break-words text-muted-foreground">
          {agent.mine ? null : <>{agent.member}, </>}
          <span className={place.mono ? "font-mono" : undefined}>{place.text}</span>,{" "}
          {grants(agent)}
          {signedIn ? (
            <>
              , signed in{" "}
              <span title={formatTimestamp(agent.createdAt) ?? undefined}>{signedIn}</span>
            </>
          ) : null}
        </p>
      </div>
      <Button
        variant="ghost"
        size="sm"
        aria-label={`Sign out ${agent.name}${owner}`}
        loading={revoke.isPending}
        onClick={() =>
          revoke.mutate(agent.id, {
            onSuccess: () =>
              toast.success(agent.kind === "slack" ? "Slack disconnected" : "Agent signed out"),
            onError: (failed) => toast.error(failed.message),
          })
        }
      >
        Sign out
      </Button>
    </li>
  );
}

function AgentCard({
  title,
  agents,
  empty,
  now,
}: {
  title: string;
  agents: AgentSession[];
  empty: string;
  now: Date;
}) {
  const titleId = useId();

  return (
    <Card role="region" aria-labelledby={titleId} className="overflow-hidden">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-3">
        <h2 id={titleId} className="text-base font-semibold">
          {title}
        </h2>
        <span className="text-xs text-muted-foreground">
          <span className="font-mono">{agents.length}</span>{" "}
          {agents.length === 1 ? "agent" : "agents"}
        </span>
      </div>
      {agents.length === 0 ? (
        <div className="flex flex-col items-center gap-2 px-6 py-10 text-center">
          <Bot className="size-5 text-muted-foreground" strokeWidth={1.5} aria-hidden="true" />
          <p className="text-sm text-muted-foreground">{empty}</p>
        </div>
      ) : (
        <ul className="divide-y divide-border">
          {agents.map((agent) => (
            <AgentRow key={agent.id} agent={agent} now={now} />
          ))}
        </ul>
      )}
    </Card>
  );
}

/**
 * The agents signed in as the person looking. An organization admin is also
 * answered with every member's, which follow in their own card so the first
 * one still means "as you". Signing one out ends it at once. Nothing shows
 * when the control plane answers "not found", which is how one that does not
 * serve agents answers.
 */
export function ConnectedAgents() {
  const now = useNow();
  const { data, error, isPending, isFetching, refetch } = useAgentSessions();

  if (error?.status === 404) {
    return null;
  }

  if (isPending) {
    return (
      <Card className="overflow-hidden" data-testid="connected-agents-loading">
        <div className="divide-y divide-border">
          {[0, 1].map((row) => (
            <div key={row} className="flex items-center gap-4 px-4 py-3">
              <Skeleton className="h-4 flex-1" />
              <Skeleton className="h-4 w-16" />
            </div>
          ))}
        </div>
      </Card>
    );
  }

  if (error) {
    return (
      <Notice
        icon={<CircleAlert className="size-5 text-muted-foreground" strokeWidth={1.5} />}
        title="Signed in agents could not be read"
        detail={error.message}
        action={
          <Button variant="outline" loading={isFetching} onClick={() => void refetch()}>
            Try again
          </Button>
        }
      />
    );
  }

  const mine = data.filter((agent) => agent.mine);
  const others = data.filter((agent) => !agent.mine);

  return (
    <>
      <AgentCard
        title="Signed in as you"
        agents={mine}
        empty="No agent is signed in as you yet. Install a plugin above to start."
        now={now}
      />
      {others.length > 0 ? (
        <AgentCard
          title="Signed in by others in your organization"
          agents={others}
          empty=""
          now={now}
        />
      ) : null}
    </>
  );
}
