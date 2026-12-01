import { Archive, Cpu, HardDrive, PlugZap } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { Card } from "@/components/ui/card";
import { useFeature } from "@/features/flags";
import {
  MetricChart,
  findMetric,
  formatMetricValue,
  useDatabaseMetrics,
} from "@/features/monitoring";
import type { MetricSeries } from "@/features/monitoring";
import { formatRelativeTime, formatTimestamp } from "@/lib/format";
import { scheduleSummary } from "../backups";
import type { Database } from "../types";

const healthKinds = ["connections", "cpu", "disk"] as const;

/** A series worth reading a number from: not pending, and with at least one point. */
function reading(series: MetricSeries | undefined): MetricSeries | undefined {
  return series && !series.pending && series.points.length > 0 ? series : undefined;
}

/**
 * How the database is doing, in four numbers: connections, CPU, storage and
 * the last backup. A metric with no reading says so rather than showing zero.
 */
export function HealthTiles({ database }: { database: Database }) {
  const metricsOn = useFeature("metrics");
  const backupsOn = useFeature("backups");
  const { data } = useDatabaseMetrics(database.id, { kinds: healthKinds, enabled: metricsOn });
  if (!metricsOn && !backupsOn) {
    return null;
  }

  const connections = reading(findMetric(data, "connections"));
  const cpu = reading(findMetric(data, "cpu"));
  const disk = reading(findMetric(data, "disk"));
  const lastBackup = formatRelativeTime(database.lastBackupAt);

  return (
    <Card aria-label="Health" role="region">
      <div className="grid grid-cols-1 divide-y divide-border sm:grid-cols-2 sm:divide-y-0 lg:grid-cols-4">
        {metricsOn ? (
          <>
            <Tile
              title="Open connections"
              icon={PlugZap}
              value={connections ? formatMetricValue(connections.current, connections.unit) : "--"}
            >
              <span className="text-xs text-muted-foreground">
                {connections ? "Right now" : "No recent data"}
              </span>
            </Tile>
            <Tile
              title="CPU, last hour"
              icon={Cpu}
              value={cpu ? formatMetricValue(cpu.current, cpu.unit) : "--"}
            >
              {cpu ? (
                <MetricChart series={cpu} compact />
              ) : (
                <span className="text-xs text-muted-foreground">No recent data</span>
              )}
            </Tile>
            <Tile
              title="Storage"
              icon={HardDrive}
              value={disk ? formatMetricValue(disk.current, disk.unit) : "--"}
            >
              <span className="text-xs text-muted-foreground">
                of <span className="font-mono">{database.storageGb}</span> GB
              </span>
              {disk && disk.unit === "percent" ? (
                <div
                  role="progressbar"
                  aria-label="Storage used"
                  aria-valuenow={Math.round(disk.current)}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  className="h-1.5 overflow-hidden rounded-full bg-muted"
                >
                  <div
                    className="h-full rounded-full bg-primary"
                    style={{ width: `${Math.min(100, Math.max(0, disk.current))}%` }}
                  />
                </div>
              ) : null}
            </Tile>
          </>
        ) : null}
        {backupsOn ? (
          <Tile
            title="Last backup"
            icon={Archive}
            value={lastBackup ?? "None yet"}
            valueTitle={formatTimestamp(database.lastBackupAt) ?? undefined}
            plainValue
          >
            <span className="text-xs text-muted-foreground">
              {scheduleSummary(database.backupSchedule).detail}
            </span>
          </Tile>
        ) : null}
      </div>
    </Card>
  );
}

function Tile({
  title,
  icon: Icon,
  value,
  valueTitle,
  plainValue,
  children,
}: {
  title: string;
  icon: LucideIcon;
  value: string;
  valueTitle?: string;
  /** A phrase rather than a number, so it is not set in mono. */
  plainValue?: boolean;
  children: ReactNode;
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1.5 px-5 py-4">
      <p className="flex items-center justify-between gap-2 text-sm text-muted-foreground">
        {title}
        <Icon className="size-4 shrink-0" strokeWidth={1.5} aria-hidden="true" />
      </p>
      <p
        className={plainValue ? "text-lg font-semibold" : "font-mono text-2xl font-semibold"}
        title={valueTitle}
      >
        {value}
      </p>
      {children}
    </div>
  );
}
