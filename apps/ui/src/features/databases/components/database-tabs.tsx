import { useEffect, useState } from "react";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { ActivityFeed } from "@/features/activity";
import { DatabaseAlertsTab } from "@/features/alerts";
import { HistoryTab } from "@/features/history";
import { useFeature } from "@/features/flags";
import type { FeatureFlagName } from "@/features/flags";
import { MetricsTab } from "@/features/monitoring";
import type { MetricKind } from "@/features/monitoring";
import { SixtaBlock } from "@/features/sixta";
import type { Backup, Database } from "../types";
import { BackupsTab } from "./backups-tab";
import { ConnectSection } from "./connect-section";
import { HealthTiles } from "./health-tiles";
import { SettingsTab } from "./settings-tab";

/**
 * The tabs, in the order the detail page fixes. Overview, History and
 * Settings are the database itself, so they have no surface of their own to
 * turn off; the other three each name one.
 */
const tabs = [
  { value: "overview", label: "Overview" },
  { value: "backups", label: "Backups", surface: "backups" },
  { value: "metrics", label: "Metrics", surface: "metrics" },
  { value: "activity", label: "Activity", surface: "activity" },
  { value: "alerts", label: "Alerts" },
  { value: "history", label: "History" },
  { value: "settings", label: "Settings" },
] as const satisfies readonly { value: string; label: string; surface?: FeatureFlagName }[];

export type DatabaseTab = (typeof tabs)[number]["value"];

type DatabaseTabsProps = {
  database: Database;
  tab: DatabaseTab;
  onTabChange: (tab: DatabaseTab) => void;
  onBackUpNow: () => void;
  /** True while a backup is being started, which is a second or two. */
  backingUp: boolean;
  /** False when the environment is offline and the hub cannot carry the request. */
  backupEnabled?: boolean;
  /** Opens the restore dialog on one backup. */
  onRestore?: (backup: Backup) => void;
  /** Opens the delete dialog from the Settings danger zone. */
  onDelete: () => void;
  /** True on a local environment, which is reached through a forwarded port. */
  local?: boolean;
  /** The chart the Metrics tab opens on, set by a chat action. */
  metricsFocus?: MetricKind;
};

export function DatabaseTabs({
  database,
  tab,
  onTabChange,
  onBackUpNow,
  backingUp,
  backupEnabled = true,
  onRestore,
  onDelete,
  local = false,
  metricsFocus,
}: DatabaseTabsProps) {
  const backupsOn = useFeature("backups");
  const metricsOn = useFeature("metrics");
  const activityOn = useFeature("activity");

  const surfaceOn: Partial<Record<FeatureFlagName, boolean>> = {
    backups: backupsOn,
    metrics: metricsOn,
    activity: activityOn,
  };
  const visible = tabs.filter((entry) => !("surface" in entry) || surfaceOn[entry.surface]);
  // The tab the page asks for can be one that is turned off, and a value with
  // no trigger leaves the strip with nothing selected.
  const reachable = visible.some((entry) => entry.value === tab);
  const current = reachable ? tab : "overview";

  // The page owns the tab, and an action that asks for a tab that is off has
  // to land somewhere rather than appear to do nothing.
  useEffect(() => {
    if (!reachable) {
      onTabChange("overview");
    }
  }, [reachable, onTabChange]);

  return (
    <Tabs value={current} onValueChange={(value) => onTabChange(value as DatabaseTab)}>
      <TabsList>
        {visible.map((entry) => (
          <TabsTrigger key={entry.value} value={entry.value}>
            {entry.label}
          </TabsTrigger>
        ))}
      </TabsList>

      <TabsContent value="overview">
        <Overview database={database} local={local} />
      </TabsContent>

      <TabsContent value="backups">
        <BackupsTab
          database={database}
          onBackUpNow={onBackUpNow}
          backingUp={backingUp}
          backupEnabled={backupEnabled}
          onRestore={onRestore}
        />
      </TabsContent>

      <TabsContent value="metrics">
        <MetricsTab databaseId={database.id} focusKind={metricsFocus} />
      </TabsContent>

      <TabsContent value="activity">
        <DatabaseActivity databaseId={database.id} />
      </TabsContent>

      <TabsContent value="alerts">
        <DatabaseAlertsTab databaseId={database.id} />
      </TabsContent>

      <TabsContent value="history">
        <HistoryTab databaseId={database.id} />
      </TabsContent>

      <TabsContent value="settings">
        <SettingsTab database={database} onDelete={onDelete} />
      </TabsContent>
    </Tabs>
  );
}

// The Live toggle is per tab state rather than page state: it belongs to the
// feed the reader is looking at, and leaving the tab is a fine time to forget
// they paused it.
function DatabaseActivity({ databaseId }: { databaseId: string }) {
  const [live, setLive] = useState(true);

  return <ActivityFeed databaseId={databaseId} live={live} onLiveChange={setLive} />;
}

/**
 * The overview: Connect leads, because reaching a new database is the first
 * thing everyone does with it, then how it is doing.
 */
function Overview({ database, local }: { database: Database; local: boolean }) {
  return (
    <div data-testid="overview-blocks" className="space-y-6">
      <section data-block="connect">
        <ConnectSection database={database} local={local} />
      </section>
      <SixtaBlock databaseId={database.id} engine={database.engine} />
      <section data-block="health">
        <HealthTiles database={database} />
      </section>
    </div>
  );
}
