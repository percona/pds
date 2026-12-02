import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { applyPage, notFoundHead, pageHead } from "../lib/head";
import { canonicalUrl, pageForPath, pages, siteOrigin } from "../lib/pages";

const template = readFileSync(join(process.cwd(), "index.html"), "utf8");

function headOf(html: string) {
  return new DOMParser().parseFromString(html, "text/html").head;
}

describe("page head", () => {
  it.each(pages.map((page) => [page.path, page] as const))("%s has its own head", (_p, page) => {
    const head = headOf(applyPage(template, page, "<main></main>"));
    const meta = (selector: string) => head.querySelector(selector)?.getAttribute("content");

    expect(head.querySelectorAll("title")).toHaveLength(1);
    expect(head.querySelectorAll('meta[name="description"]')).toHaveLength(1);
    expect(head.querySelector("title")?.textContent).toBe(page.title);
    expect(page.title.length).toBeGreaterThanOrEqual(30);
    expect(page.title.length).toBeLessThanOrEqual(60);
    expect(page.description.length).toBeGreaterThanOrEqual(120);
    expect(page.description.length).toBeLessThanOrEqual(160);
    expect(meta('meta[name="description"]')).toBe(page.description);
    expect(head.querySelector('link[rel="canonical"]')?.getAttribute("href")).toBe(
      canonicalUrl(page),
    );
    expect(meta('meta[property="og:title"]')).toBe(page.title);
    expect(meta('meta[property="og:description"]')).toBe(page.description);
    expect(meta('meta[property="og:url"]')).toBe(canonicalUrl(page));
    expect(meta('meta[property="og:type"]')).toBe("website");
    expect(meta('meta[property="og:site_name"]')).toBe("Percona Database Service");
    expect(meta('meta[property="og:image"]')).toBe(`${siteOrigin}/og-image.png`);
    expect(meta('meta[name="twitter:card"]')).toBe("summary_large_image");
    expect(head.querySelectorAll('script[type="application/ld+json"]')).toHaveLength(1);
  });

  it("puts the rendered page inside the root element", () => {
    const html = applyPage(template, pages[0], "<main>prerendered</main>");

    expect(html).toContain('<div id="root"><main>prerendered</main></div>');
  });

  it("keeps dollar signs in page text literal", () => {
    expect(applyPage(template, pages[0], "<p>$& and $$ and $1</p>")).toContain(
      '<div id="root"><p>$& and $$ and $1</p></div>',
    );
  });

  it.each([
    ["/", "home"],
    ["/index.html", "home"],
    ["/byoc", "byoc"],
    ["/byoc/", "byoc"],
    ["/byoc/index.html", "byoc"],
    ["/nope/", undefined],
  ])("finds the page %s serves", (path, id) => {
    expect(pageForPath(path)?.id).toBe(id);
  });

  it("escapes text that would break out of an attribute", () => {
    const head = pageHead({ ...pages[0], description: 'a "quoted" <b>' });

    expect(head).toContain('content="a &quot;quoted&quot; &lt;b&gt;"');
  });

  it("keeps index.html's title and description the home page's, for the dev server", () => {
    const head = headOf(template);

    expect(head.querySelector("title")?.textContent).toBe(pages[0].title);
    expect(head.querySelector('meta[name="description"]')?.getAttribute("content")).toBe(
      pages[0].description,
    );
  });

  it("marks the not found page noindex and gives it no canonical", () => {
    expect(notFoundHead()).toContain('<meta name="robots" content="noindex" />');
    expect(notFoundHead()).not.toContain("canonical");
  });
});
