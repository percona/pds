import { Globe, Lock, Server } from "lucide-react";
import { cn } from "@/lib/utils";
import { accessSummary } from "../access";
import type { Database } from "../types";

const toneClass = {
  muted: "text-muted-foreground",
  warning: "text-warning",
  success: "text-success",
} as const;

/** Where the database takes connections from, as icon and text. */
export function AccessSummary({
  database,
  local,
  className,
}: {
  database: Database;
  local?: boolean;
  className?: string;
}) {
  const summary = accessSummary(database, local);
  const Icon =
    summary.visibility === "cluster" ? Server : summary.visibility === "private" ? Lock : Globe;

  return (
    <span
      data-testid="access-summary"
      title="Access is chosen when a database is created"
      className={cn("inline-flex items-center gap-1.5", className)}
    >
      <Icon
        className={cn("size-3.5 shrink-0", toneClass[summary.tone])}
        strokeWidth={1.5}
        aria-hidden="true"
      />
      {summary.text}
    </span>
  );
}
