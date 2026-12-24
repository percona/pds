import { DatabaseBackup, Scaling } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Feature } from "@/features/flags";
import { databaseStatus } from "../status";
import type { Database } from "../types";
import { AccessSummary } from "./access-summary";
import { EngineIcon, engineLabel } from "./engine-icon";
import { StatusPill } from "./status-pill";

type DatabaseHeaderProps = {
  database: Database;
  onScale: () => void;
  onBackUpNow: () => void;
  /** True while a backup is being started, which is a second or two. */
  backingUp: boolean;
  /** False when the environment is offline and the hub cannot carry the request. */
  backupEnabled?: boolean;
  /** True on a local environment, which is reached through a forwarded port. */
  local?: boolean;
};

/**
 * The detail header: the name, the facts that do not change from tab to tab,
 * and the two everyday actions. Connect leads the Overview, and Delete lives in
 * Settings, where it is out of the way of a routine click.
 */
export function DatabaseHeader({
  database,
  onScale,
  onBackUpNow,
  backingUp,
  backupEnabled = true,
  local = false,
}: DatabaseHeaderProps) {
  const status = databaseStatus(database);

  return (
    <header
      data-testid="database-header"
      className="flex flex-wrap items-start justify-between gap-4"
    >
      <div className="min-w-0 space-y-1">
        <h1 className="font-mono text-2xl font-semibold tracking-tight break-words">
          {database.name}
        </h1>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 pt-1 text-xs text-muted-foreground">
          <StatusPill kind={status.kind} label={status.label} />
          <span className="inline-flex items-center gap-1.5">
            <EngineIcon engine={database.engine} className="size-3.5" />
            {engineLabel(database.engine, database.version)}
          </span>
          <span>
            Members: <span className="font-mono">{database.members}</span>
          </span>
          <AccessSummary database={database} local={local} />
        </div>
      </div>

      <div data-testid="database-actions" className="flex flex-wrap items-center gap-2">
        <Button variant="outline" onClick={onScale}>
          <Scaling strokeWidth={1.5} aria-hidden="true" />
          Scale
        </Button>
        <Feature name="backups">
          <Button
            variant="outline"
            loading={backingUp}
            disabled={!backupEnabled}
            onClick={onBackUpNow}
          >
            {backingUp ? null : <DatabaseBackup strokeWidth={1.5} aria-hidden="true" />}
            {backingUp ? "Backing up..." : "Back up now"}
          </Button>
        </Feature>
      </div>
    </header>
  );
}
