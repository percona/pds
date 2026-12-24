import type { ReactNode } from "react";
import { App } from "./App";
import { PageLayout } from "./components/page-layout";
import type { PageId } from "./lib/pages";
import { AiAgentsPage } from "./pages/ai-agents";
import { AlternativesPage } from "./pages/alternatives";
import { ByocPage } from "./pages/byoc";
import { CostOnAwsPage } from "./pages/cost-on-aws";
import { NotFoundPage } from "./pages/not-found";
import { PdsVsRdsPage } from "./pages/pds-vs-amazon-rds";
import { SlackDataHandlingPage } from "./pages/slack-data-handling";

const content: Record<Exclude<PageId, "home">, () => ReactNode> = {
  cost: CostOnAwsPage,
  rds: PdsVsRdsPage,
  byoc: ByocPage,
  alternatives: AlternativesPage,
  agents: AiAgentsPage,
  slack: SlackDataHandlingPage,
};

/** The whole document body for a page, or the not found page for no page. */
export function Root({ page }: { page: PageId | undefined }) {
  if (page === "home") return <App />;
  const Content = page ? content[page] : NotFoundPage;
  return (
    <PageLayout>
      <Content />
    </PageLayout>
  );
}
