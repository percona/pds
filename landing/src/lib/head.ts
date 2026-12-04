import { canonicalUrl, type Page, siteOrigin } from "./pages";
import { productName } from "./site";
import { structuredData } from "./structured-data";

const ogImage = `${siteOrigin}/og-image.png`;

function escapeAttr(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/"/g, "&quot;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;");
}

// JSON inside a script element ends at the first "</script", so "<" is escaped.
function jsonForScript(value: unknown): string {
  return JSON.stringify(value).replace(/</g, "\\u003c");
}

/** The title, description, canonical link, social card tags and JSON-LD of a page. */
export function pageHead(page: Page): string {
  const url = canonicalUrl(page);
  const title = escapeAttr(page.title);
  const description = escapeAttr(page.description);
  return [
    `<title>${title}</title>`,
    `<meta name="description" content="${description}" />`,
    `<link rel="canonical" href="${url}" />`,
    `<meta property="og:type" content="website" />`,
    `<meta property="og:site_name" content="${productName}" />`,
    `<meta property="og:title" content="${title}" />`,
    `<meta property="og:description" content="${description}" />`,
    `<meta property="og:url" content="${url}" />`,
    `<meta property="og:image" content="${ogImage}" />`,
    `<meta property="og:image:width" content="1200" />`,
    `<meta property="og:image:height" content="630" />`,
    `<meta name="twitter:card" content="summary_large_image" />`,
    `<script type="application/ld+json">${jsonForScript(structuredData(page))}</script>`,
  ].join("\n    ");
}

/** The head of the 404 page, which search engines should not index. */
export function notFoundHead(): string {
  return [
    `<title>Page not found | ${productName}</title>`,
    `<meta name="robots" content="noindex" />`,
  ].join("\n    ");
}

/**
 * Turns the built index.html into a page: swaps its title and description for
 * the page's head and puts the prerendered markup inside the root element.
 */
export function applyHead(template: string, head: string, body: string): string {
  const withoutDefaults = template
    .replace(/\s*<title>[\s\S]*?<\/title>/, "")
    .replace(/\s*<meta\s+name="description"[\s\S]*?\/?>/, "");
  // Function replacements, because page text such as "$&" would be read as a pattern.
  return withoutDefaults
    .replace("</head>", () => `    ${head}\n  </head>`)
    .replace('<div id="root"></div>', () => `<div id="root">${body}</div>`);
}

export function applyPage(template: string, page: Page, body: string): string {
  return applyHead(template, pageHead(page), body);
}
