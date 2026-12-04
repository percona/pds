import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

const osanoSrc =
  "https://cmp.osano.com/Azqe5vTyLOSbN3OuT/49ad85b5-0418-4794-ab81-7599dddd534c/osano.js";
const tagManagerSrc = "https://www.googletagmanager.com/gtm.js?id=GTM-K3V6CLX8";

describe("index.html analytics tags", () => {
  const html = readFileSync(join(process.cwd(), "index.html"), "utf8");
  const head = /<head>([\s\S]*)<\/head>/.exec(html)?.[1] ?? "";
  const scriptTag = (src: string) =>
    new RegExp(`<script(\\s+async)?\\s+src="${src.replace(/[.?]/g, "\\$&")}"\\s*></script>`).exec(
      head,
    );

  it("loads the Osano consent script synchronously, so it can block tags until consent", () => {
    const osano = scriptTag(osanoSrc);
    expect(osano).not.toBeNull();
    expect(osano?.[1]).toBeUndefined();
  });

  it("loads the Google Tag Manager container without blocking the page", () => {
    expect(scriptTag(tagManagerSrc)?.[1]).toBeDefined();
  });

  it("loads Osano before Google Tag Manager", () => {
    expect(head.indexOf(osanoSrc)).toBeGreaterThan(-1);
    expect(head.indexOf(osanoSrc)).toBeLessThan(head.indexOf(tagManagerSrc));
  });

  it("does not also load gtag.js directly, which would count each visit twice", () => {
    expect(head).not.toContain("googletagmanager.com/gtag/js");
  });
});
