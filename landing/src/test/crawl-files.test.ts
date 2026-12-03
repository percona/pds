import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { canonicalUrl, pages, siteOrigin } from "../lib/pages";
import { sitemapXml } from "../lib/sitemap";
import { bannedNameHits, bareClusterHits } from "../../../apps/ui/src/lib/visible-copy";

const publicFile = (name: string) => readFileSync(join(process.cwd(), "public", name), "utf8");

describe("robots.txt", () => {
  const robots = publicFile("robots.txt");

  it("allows the site and keeps crawlers out of the API", () => {
    expect(robots).toMatch(/^User-agent: \*$/m);
    expect(robots).toMatch(/^Allow: \/$/m);
    expect(robots).toMatch(/^Disallow: \/api\/$/m);
  });

  // A page robots.txt blocks is never fetched, so its noindex tag is never read
  // and the address can still be listed. The console carries the tag instead.
  it("lets crawlers fetch the console so they can read its noindex tag", () => {
    expect(robots).not.toMatch(/^Disallow: \/app\/?$/m);
  });

  it("points to the sitemap", () => {
    expect(robots).toContain(`Sitemap: ${siteOrigin}/sitemap.xml`);
  });
});

describe("sitemap.xml", () => {
  const xml = sitemapXml(pages, "2026-12-01");
  const doc = new DOMParser().parseFromString(xml, "application/xml");

  it("is well formed sitemap XML", () => {
    expect(doc.querySelector("parsererror")).toBeNull();
    expect(doc.documentElement.namespaceURI).toBe("http://www.sitemaps.org/schemas/sitemap/0.9");
  });

  it("lists every page once with the build date", () => {
    const locs = [...doc.getElementsByTagName("loc")].map((l) => l.textContent);

    expect(locs).toEqual(pages.map(canonicalUrl));
    for (const lastmod of doc.getElementsByTagName("lastmod")) {
      expect(lastmod.textContent).toBe("2026-12-01");
    }
  });

  it("leaves the console out", () => {
    const locs = [...doc.getElementsByTagName("loc")].map((l) => l.textContent ?? "");

    expect(locs.filter((loc) => loc.includes("/app/"))).toEqual([]);
  });
});

describe("llms.txt", () => {
  const llms = publicFile("llms.txt");

  it("opens with an H1 and a summary", () => {
    expect(llms).toMatch(/^# Percona Database Service\n\n> /);
  });

  it("links every page and the repository in Markdown", () => {
    for (const page of pages) {
      expect(llms).toContain(`](${canonicalUrl(page)})`);
    }
    expect(llms).toContain("](https://github.com/percona/pds)");
  });

  it("follows the customer copy rules", () => {
    expect(bannedNameHits([llms])).toEqual([]);
    expect(bareClusterHits([llms])).toEqual([]);
    expect(llms).not.toMatch(/[\u2013\u2014]/);
  });
});
