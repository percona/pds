import { useState } from "react";
import { PageHeader } from "@/components/layout/page-header";
import { ActivityFeed } from "@/features/activity";
import { useSession } from "@/features/auth";

/**
 * Everything the control plane did, across every database and connection.
 * The per database view is the Activity tab on the detail page; this is the
 * environment wide one.
 */
export function ActivityPage() {
  const [live, setLive] = useState(true);
  const organization = useSession().data?.organization;

  return (
    <div className="space-y-6">
      <PageHeader
        title="Activity"
        description={`Every change made${organization ? ` in ${organization}` : ""} through the console, Chat, AI agents and the API, newest first.`}
      />

      <ActivityFeed live={live} onLiveChange={setLive} filterable />
    </div>
  );
}
