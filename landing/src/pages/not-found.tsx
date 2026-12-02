import { buttonVariants } from "@/components/ui/button";

export function NotFoundPage() {
  return (
    <section className="px-6 py-24">
      <div className="mx-auto max-w-xl space-y-4 text-center">
        <p className="font-mono text-sm text-muted-foreground">404</p>
        <h1 className="text-3xl font-semibold tracking-tight">Page not found</h1>
        <p className="text-muted-foreground">
          There is nothing at this address. It may have moved, or the link may be mistyped.
        </p>
        <a href="/" className={buttonVariants()}>
          Go to the home page
        </a>
      </div>
    </section>
  );
}
