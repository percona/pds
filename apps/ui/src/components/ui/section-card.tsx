import { useId, type ComponentProps, type ReactNode } from "react";
import { Card } from "@/components/ui/card";
import { cn } from "@/lib/utils";

type SectionCardProps = Omit<ComponentProps<"div">, "title"> & {
  title: string;
  /** What sits at the right of the heading: a count, a short note or one small action. */
  aside?: ReactNode;
  /** A sentence under a rule at the bottom of the card. */
  footer?: ReactNode;
};

/** A card with a heading row, for one section of a page such as a list and its count. */
export function SectionCard({
  title,
  aside,
  footer,
  className,
  children,
  ...props
}: SectionCardProps) {
  const headingId = useId();

  return (
    <Card
      role="region"
      aria-labelledby={headingId}
      className={cn("overflow-hidden", className)}
      {...props}
    >
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-border px-5 py-4">
        <h2 id={headingId} className="text-base font-semibold">
          {title}
        </h2>
        {aside ? <div className="text-xs text-muted-foreground">{aside}</div> : null}
      </div>
      {children}
      {footer ? (
        <p className="border-t border-border px-5 py-3 text-xs text-muted-foreground">{footer}</p>
      ) : null}
    </Card>
  );
}

type SectionEmptyProps = {
  icon: ReactNode;
  title?: string;
  detail: string;
  action?: ReactNode;
};

/** The empty state inside a section card: an icon, what is missing, and at most one action. */
export function SectionEmpty({ icon, title, detail, action }: SectionEmptyProps) {
  return (
    <div className="flex flex-col items-center gap-3 px-6 py-12 text-center">
      {icon}
      <div className="space-y-1">
        {title ? <p className="text-sm font-medium">{title}</p> : null}
        <p className="max-w-md text-sm text-muted-foreground">{detail}</p>
      </div>
      {action}
    </div>
  );
}
