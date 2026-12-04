import type { ReactNode } from "react";

/** A text page: an eyebrow, the page's one h1, a lead paragraph, then its sections. */
export function Article({
  eyebrow,
  title,
  lead,
  children,
}: {
  eyebrow: string;
  title: string;
  lead: ReactNode;
  children: ReactNode;
}) {
  return (
    <article className="px-6 py-16 sm:py-24">
      <div className="mx-auto max-w-3xl space-y-12">
        <header className="space-y-4">
          <p className="text-sm font-medium text-primary">{eyebrow}</p>
          <h1 className="text-3xl font-semibold tracking-tight text-balance sm:text-4xl">
            {title}
          </h1>
          <p className="text-lg text-muted-foreground text-pretty">{lead}</p>
        </header>
        {children}
      </div>
    </article>
  );
}

export function ArticleSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="space-y-4 text-base text-muted-foreground [&_strong]:font-medium [&_strong]:text-foreground">
      <h2 className="text-2xl font-semibold tracking-tight text-foreground">{title}</h2>
      {children}
    </section>
  );
}

/** A comparison table with a header row and one row heading per line. */
export function DataTable({
  caption,
  columns,
  rows,
}: {
  caption: string;
  columns: readonly string[];
  rows: readonly (readonly ReactNode[])[];
}) {
  return (
    <div className="overflow-x-auto rounded-lg border border-border bg-card">
      <table className="w-full min-w-[36rem] border-collapse text-sm">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr className="border-b border-border text-xs text-muted-foreground">
            {columns.map((column) => (
              <th key={column} scope="col" className="px-4 py-3 text-left font-medium">
                {column}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map(([heading, ...cells], index) => (
            <tr key={index} className="border-b border-border align-top last:border-b-0">
              <th scope="row" className="px-4 py-3 text-left font-medium text-foreground">
                {heading}
              </th>
              {cells.map((cell, cellIndex) => (
                <td key={cellIndex} className="px-4 py-3 text-muted-foreground">
                  {cell}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
