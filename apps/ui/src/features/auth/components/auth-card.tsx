import type { ReactNode } from "react";
import { ThemeToggle } from "@/components/layout/theme-toggle";
import { shortenedProductName } from "@/lib/product";
import { assetUrl } from "@/lib/base-path";
import { cn } from "@/lib/utils";

type AuthCardProps = {
  title: string;
  description: string;
  children: ReactNode;
  /** A card with more to read than a sign in form. */
  wide?: boolean;
};

/**
 * The frame around signing in and setting a password. There is no sidebar to
 * sit in yet, so a row above the card carries the product mark and the theme
 * toggle: a customer who prefers dark should not have to sign in on a white
 * screen first.
 */
export function AuthCard({ title, description, children, wide = false }: AuthCardProps) {
  return (
    <div className="min-h-screen bg-background text-foreground">
      <main className="flex flex-col items-center gap-5 px-4 pt-10 pb-16 sm:pt-16">
        <div
          className={cn("flex w-full items-center justify-between", wide ? "max-w-lg" : "max-w-sm")}
        >
          <span className="flex items-center gap-2 p-1">
            <img src={assetUrl("percona-mark.svg")} alt="" className="size-5" />
            <span className="text-sm font-semibold tracking-tight">{shortenedProductName}</span>
          </span>
          <ThemeToggle />
        </div>
        <div
          className={cn(
            "w-full animate-fade-in space-y-5 rounded-lg border border-border bg-card p-5 sm:p-6",
            wide ? "max-w-lg" : "max-w-sm",
          )}
        >
          <div className="space-y-1.5">
            <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
            <p className="text-sm text-muted-foreground">{description}</p>
          </div>
          {children}
        </div>
      </main>
    </div>
  );
}
