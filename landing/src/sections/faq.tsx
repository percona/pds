import { ChevronDown } from "lucide-react";
import { SectionHeading } from "@/components/section-heading";
import { faqs } from "@/lib/faq";
import { sectionIds } from "@/lib/site";

export function Faq() {
  return (
    <section id={sectionIds.faq} aria-labelledby="faq-title" className="px-6 py-24">
      <div className="mx-auto grid max-w-6xl gap-12 lg:grid-cols-[1fr_2fr]">
        <SectionHeading id="faq-title" eyebrow="FAQ" title="Questions">
          Sign in covers the console.
        </SectionHeading>

        <div className="divide-y divide-border border-y border-border">
          {faqs.map(({ q, a }) => (
            <details key={q} className="group">
              <summary className="flex cursor-pointer list-none items-center justify-between gap-4 rounded-md py-4 text-sm font-medium [&::-webkit-details-marker]:hidden">
                {q}
                <ChevronDown
                  className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180"
                  strokeWidth={1.5}
                  aria-hidden="true"
                />
              </summary>
              <p className="pb-5 text-sm text-muted-foreground">{a}</p>
            </details>
          ))}
        </div>
      </div>
    </section>
  );
}
