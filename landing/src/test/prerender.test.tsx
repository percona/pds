import { describe, expect, it } from "vitest";
import { renderNotFound, renderPage } from "../entry-server";
import { faqs } from "../lib/faq";
import { pages } from "../lib/pages";
import { bannedNameHits, bareClusterHits } from "../../../apps/ui/src/lib/visible-copy";

// What a crawler that runs no JavaScript reads: the prerendered markup as text.
function textOf(html: string): string {
  const doc = new DOMParser().parseFromString(`<body>${html}</body>`, "text/html");
  return (doc.body.textContent ?? "").replace(/\s+/g, " ");
}

describe("prerendered pages", () => {
  it.each(pages.map((page) => [page.path, page] as const))(
    "renders %s with one h1 and its text in the markup",
    (_path, page) => {
      const html = renderPage(page);
      const doc = new DOMParser().parseFromString(`<body>${html}</body>`, "text/html");

      expect(doc.querySelectorAll("h1")).toHaveLength(1);
      expect(textOf(html).split(" ").length).toBeGreaterThan(250);
    },
  );

  it("puts the home page's heading, prices and every FAQ answer in the markup", () => {
    const text = textOf(renderPage(pages[0]));

    expect(text).toContain("MySQL, PostgreSQL, and MongoDB on Amazon EKS, backed by Percona.");
    expect(text).toContain("$0");
    expect(text).toContain("Compare plans");
    for (const { q, a } of faqs) {
      expect(text).toContain(q);
      expect(text).toContain(a);
    }
  });

  it("links every page from every other page, so crawlers find them all", () => {
    for (const page of pages) {
      const html = renderPage(page);
      for (const other of pages) {
        expect(html, `${page.path} links ${other.path}`).toContain(`href="${other.path}"`);
      }
    }
  });

  // The copy lint reads source text and renders only the home page. Table rows and
  // leads on these pages are plain strings it does not read, so the render is checked.
  it.each(pages.slice(1).map((page) => [page.path, page] as const))(
    "keeps %s to the customer copy rules",
    (_path, page) => {
      const text = textOf(renderPage(page));

      expect(bannedNameHits([text])).toEqual([]);
      expect(bareClusterHits([text])).toEqual([]);
      expect(text).not.toMatch(/[\u2013\u2014!]/);
    },
  );

  it("renders a not found page that links home", () => {
    const html = renderNotFound();

    expect(textOf(html)).toContain("Page not found");
    expect(html).toContain('href="/"');
  });
});
