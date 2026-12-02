import { StrictMode } from "react";
import { renderToString } from "react-dom/server";
import type { Page } from "./lib/pages";
import { Root } from "./root";

export { applyHead, applyPage, notFoundHead } from "./lib/head";
export { pages } from "./lib/pages";
export { sitemapXml } from "./lib/sitemap";

/** The markup the build writes into a page's root element. */
export function renderPage(page: Page): string {
  return renderToString(
    <StrictMode>
      <Root page={page.id} />
    </StrictMode>,
  );
}

export function renderNotFound(): string {
  return renderToString(
    <StrictMode>
      <Root page={undefined} />
    </StrictMode>,
  );
}
