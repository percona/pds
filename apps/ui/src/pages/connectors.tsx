import { PageHeader } from "@/components/layout/page-header";
import { useSession } from "@/features/auth";
import { ConnectionsPanel } from "@/features/connections";

/** Organization keys. Everyone can see which are connected; admins change them. */
export function ConnectorsPage() {
  const organization = useSession().data?.organization ?? "your organization";

  return (
    <div className="space-y-6">
      <PageHeader
        title="Connectors"
        description={`Keys and tokens PDS uses for ${organization} in other services. Admins add and change them, and a stored key never comes back on screen.`}
      />
      <ConnectionsPanel />
    </div>
  );
}
