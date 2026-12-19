import { PageHeader } from "@/components/layout/page-header";
import { defaultOrigin } from "@/features/agents";
import { SlackConnection } from "@/features/slack";

/** The organization's Slack workspace. Admins only: the route guards it. */
export function SlackPage() {
  const selfHosted = window.location.origin !== defaultOrigin;

  return (
    <div className="animate-fade-in space-y-6">
      <PageHeader
        title="Slack"
        description="Connect your organization's Slack workspace to PDS. A stored token never comes back on screen."
      />
      <SlackConnection selfHosted={selfHosted} />
    </div>
  );
}
