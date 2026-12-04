import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { pages } from "../lib/pages";
import { structuredData } from "../lib/structured-data";
import { Faq } from "../sections/faq";

type Node = Record<string, unknown> & { "@type": string };

function graph(pageIndex: number): Node[] {
  return structuredData(pages[pageIndex])["@graph"] as Node[];
}

describe("structured data", () => {
  it("names Percona as the publisher of the software", () => {
    const nodes = graph(0);
    const org = nodes.find((n) => n["@type"] === "Organization")!;
    const app = nodes.find((n) => n["@type"] === "SoftwareApplication")!;

    expect(org.name).toBe("Percona");
    expect(app.name).toBe("Percona Database Service");
    expect(app.alternateName).toBe("PDS");
    expect(app.codeRepository).toBe("https://github.com/percona/pds");
    expect(app.publisher).toEqual({ "@id": org["@id"] });
    expect(app.offers).toMatchObject({ price: "0", priceCurrency: "USD" });
  });

  it("builds the FAQ schema from the questions the page shows", () => {
    render(<Faq />);
    const shown = [...document.querySelectorAll("#faq summary")].map((s) => s.textContent);
    const faq = graph(0).find((n) => n["@type"] === "FAQPage")!;
    const questions = faq.mainEntity as { name: string; acceptedAnswer: { text: string } }[];

    expect(questions.map((q) => q.name)).toEqual(shown);
    for (const q of questions) {
      expect(document.body.textContent).toContain(q.acceptedAnswer.text);
    }
  });

  it("gives every other page a WebPage node and no FAQ", () => {
    for (let i = 1; i < pages.length; i++) {
      const types = graph(i).map((n) => n["@type"]);
      expect(types).toContain("WebPage");
      expect(types).not.toContain("FAQPage");
    }
  });
});
