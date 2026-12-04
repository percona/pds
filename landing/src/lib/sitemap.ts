import { canonicalUrl, type Page } from "./pages";

/** The sitemap for the prerendered pages. lastmod is the build date, as YYYY-MM-DD. */
export function sitemapXml(pages: readonly Page[], lastmod: string): string {
  const urls = pages
    .map((page) => `  <url><loc>${canonicalUrl(page)}</loc><lastmod>${lastmod}</lastmod></url>`)
    .join("\n");
  return `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
${urls}
</urlset>
`;
}
