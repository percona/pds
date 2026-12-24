import { useSearchParams } from "react-router";
import { PageHeader } from "@/components/layout/page-header";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { defaultOrigin } from "@/features/agents";
import { useIsAdmin, useSession } from "@/features/auth";
import { ConnectionsPanel } from "@/features/connections";
import { SlackConnection } from "@/features/slack";

/**
 * Organization keys, which everyone can see and admins change, and the
 * organization's Slack workspace, which only admins see.
 */
export function ConnectorsPage() {
  const organization = useSession().data?.organization ?? "your organization";

  return (
    <div className="space-y-6">
      <PageHeader
        title="Connectors"
        description={`Keys, tokens and workspaces PDS uses for ${organization} in other services. Admins add and change them, and a stored key or token never comes back on screen.`}
      />
      {useIsAdmin() ? <AdminTabs /> : <ConnectionsPanel />}
    </div>
  );
}

function AdminTabs() {
  const [params, setParams] = useSearchParams();
  const tab = params.get("tab") === "slack" ? "slack" : "general";

  return (
    <Tabs
      value={tab}
      onValueChange={(value) =>
        setParams(value === "slack" ? { tab: value } : {}, { replace: true })
      }
    >
      <TabsList aria-label="Connector sections">
        <TabsTrigger value="general">General</TabsTrigger>
        <TabsTrigger value="slack">Slack</TabsTrigger>
      </TabsList>
      <TabsContent value="general">
        <ConnectionsPanel />
      </TabsContent>
      <TabsContent value="slack">
        <SlackConnection selfHosted={window.location.origin !== defaultOrigin} />
      </TabsContent>
    </Tabs>
  );
}
