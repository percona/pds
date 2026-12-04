import type { Plugin } from "vite";

// Osano holds back every script it cannot classify until the visitor consents,
// and that includes the page's own bundle, which leaves the page blank. Vite
// rewrites the entry script tag and drops attributes it does not know, so the
// mark is added to the built HTML rather than written in index.html.
export function markModuleScriptsEssential(html: string): string {
  return html.replace(
    /<script type="module"(?! data-osano=)/g,
    '<script type="module" data-osano="ESSENTIAL"',
  );
}

export function osanoEssential(): Plugin {
  return {
    name: "osano-essential",
    transformIndexHtml: { order: "post", handler: markModuleScriptsEssential },
  };
}
