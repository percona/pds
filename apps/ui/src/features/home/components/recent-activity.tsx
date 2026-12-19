import { ScrollText } from "lucide-react";
import { Link } from "react-router";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import {
  describeAction,
  describeOutcome,
  useActivity,
  type ActivityEntry,
} from "@/features/activity";
import { formatRelativeTime, formatTimestamp } from "@/lib/format";

const shown = 5;

/**
 * The last few recorded changes. A control plane built without the activity
 * log answers 501, and then there is nothing to show and nowhere to link, so
 * the section is left out.
 */
export function RecentActivity() {
  const activity = useActivity({ live: false });

  if (activity.error?.status === 501) {
    return null;
  }

  return (
    <Card className="overflow-hidden" role="region" aria-labelledby="activity-heading">
      <div className="flex items-center justify-between gap-3 border-b border-border px-5 py-4">
        <h2 id="activity-heading" className="text-base font-semibold">
          Recent activity
        </h2>
        <Link
          to="/activity"
          className="rounded-md text-xs font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          View all
        </Link>
      </div>
      {activity.isPending ? (
        <div className="space-y-3 px-5 py-4" data-testid="activity-loading">
          {[0, 1, 2].map((row) => (
            <Skeleton key={row} className="h-4 w-full" />
          ))}
        </div>
      ) : activity.error ? (
        <p className="px-5 py-4 text-sm text-muted-foreground">
          Activity could not be read. {activity.error.message}
        </p>
      ) : activity.entries.length === 0 ? (
        <div className="flex flex-col items-center gap-2 px-5 py-10 text-center">
          <ScrollText
            className="size-5 text-muted-foreground"
            strokeWidth={1.5}
            aria-hidden="true"
          />
          <p className="text-sm text-muted-foreground">Nothing has changed yet.</p>
        </div>
      ) : (
        <ul className="divide-y divide-border">
          {activity.entries.slice(0, shown).map((entry) => (
            <ActivityLine key={entry.id} entry={entry} />
          ))}
        </ul>
      )}
    </Card>
  );
}

/** The environment a database id starts with, when the entry names a database. */
function environmentOf(entry: ActivityEntry): string | undefined {
  const slash = entry.databaseId?.indexOf("/") ?? -1;

  return slash > 0 ? entry.databaseId?.slice(0, slash) : undefined;
}

/**
 * The verb a Home line reads with, past tense, because Home tells what
 * happened. An action this build does not know reads by its label instead.
 */
const pastTense: Record<string, string> = {
  "database.create": "created",
  "database.scale": "scaled",
  "database.backup": "backed up",
  "database.backup-schedule": "turned on the backup schedule of",
  "database.restore": "restored",
  "database.delete": "deleted",
  "connection.update": "updated the connection to",
  "connection.delete": "removed the connection to",
  "monitoring.password-read": "copied the monitoring password of",
  "database.credential-read": "read the connection string of",
  "agent.revoke": "signed out",
  "slack.connect": "connected",
  "slack.disconnect": "disconnected",
  "slack.channel_map": "mapped a channel in",
  "slack.channel_unmap": "unmapped a channel in",
  "slack.broken": "lost the connection to",
  "slack.link": "linked the Slack account",
  "slack.unlink": "unlinked the Slack account",
  "invitation.create": "invited",
  "invitation.resend": "resent the invite to",
  "invitation.revoke": "revoked the invite to",
  "invitation.claim": "accepted the invite as",
  "invitation.refuse": "had an invite refused for",
  "support_access.open": "opened support access on",
  "support_access.extend": "extended support access on",
  "support_access.end": "ended support access on",
  "support_access.expire": "ended on",
  "environment.create": "created",
  "environment.retry": "retried the run of",
  "environment.upgrade": "updated",
  "environment.rebuild": "rebuilt",
  "environment.delete": "deleted",
  "environment.defer": "deferred the upgrade of",
  "environment.maintenance-window": "set the maintenance window of",
  "cloud_connection.remove": "removed the AWS account",
};

function ActivityLine({ entry }: { entry: ActivityEntry }) {
  const action = describeAction(entry.action);
  const outcome = describeOutcome(entry.outcome, entry.action);
  const environment = environmentOf(entry);
  // A window that closes by itself is recorded as the system's doing.
  const who =
    entry.actor === "System"
      ? "Support access"
      : entry.agent
        ? `${entry.agent} for ${entry.actor}`
        : entry.actor;
  const verb = pastTense[entry.action];
  const when = formatRelativeTime(entry.at);

  return (
    <li className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-3 px-5 py-3">
      <action.icon
        className="mt-0.5 size-3.5 text-muted-foreground"
        strokeWidth={1.5}
        aria-hidden="true"
      />
      <p className="min-w-0 text-sm break-words">
        <Link
          to={`/activity/${entry.id}`}
          className="rounded-md hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          {verb ? `${who} ${verb}` : `${who}: ${action.label}`}
        </Link>{" "}
        <span className="font-mono">{entry.target}</span>
        {environment && environment !== entry.target ? (
          <span className="text-muted-foreground">
            {" "}
            on <span className="font-mono">{environment}</span>
          </span>
        ) : null}
        {entry.outcome === "failed" ? (
          <Badge variant={outcome.variant} className="ml-2 align-middle">
            <outcome.icon className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
            {outcome.label}
          </Badge>
        ) : null}
      </p>
      <span
        className="font-mono text-xs whitespace-nowrap text-muted-foreground"
        title={formatTimestamp(entry.at) ?? undefined}
      >
        {when ?? ""}
      </span>
    </li>
  );
}
