import { FlaskConical } from "lucide-react";
import { badgeVariants } from "@/components/ui/badge";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";

/** The label under the product name, and the popup it opens. */
export function TechnicalPreviewNotice({ compact = false }: { compact?: boolean }) {
  return (
    <Dialog>
      <DialogTrigger
        aria-label="Technical Preview, open the disclaimer"
        className={cn(
          "text-muted-foreground hover:text-foreground",
          compact
            ? cn(
                badgeVariants({ variant: "outline" }),
                "size-7 justify-center px-0 hover:bg-accent",
              )
            : "w-fit whitespace-nowrap rounded-md text-xs leading-4 underline-offset-2 hover:underline",
        )}
      >
        {compact ? (
          <>
            <FlaskConical className="size-3" strokeWidth={1.5} aria-hidden="true" />
            <span className="sr-only">Technical Preview</span>
          </>
        ) : (
          "Technical Preview"
        )}
      </DialogTrigger>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Technical Preview</DialogTitle>
          <DialogDescription>Percona Database Service is a technical preview.</DialogDescription>
        </DialogHeader>
        <div className="space-y-3 text-sm text-muted-foreground">
          <p>PDS is not covered by Percona support commitments,</p>
          <p>For now, it's not recommended for production, use with caution.</p>
        </div>
      </DialogContent>
    </Dialog>
  );
}
