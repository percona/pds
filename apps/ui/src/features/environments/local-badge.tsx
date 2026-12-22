import { Laptop } from "lucide-react";
import { Badge } from "@/components/ui/badge";

/** Marks an environment that joined with --local, on a Kubernetes cluster its owner runs. */
export function LocalBadge({ label = "Local" }: { label?: string }) {
  return (
    <Badge variant="outline" className="shrink-0 px-2 py-0 font-sans text-muted-foreground">
      <Laptop className="size-3" strokeWidth={1.5} aria-hidden="true" />
      {label}
    </Badge>
  );
}
