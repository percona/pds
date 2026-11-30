import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

const measurementId = "G-W58G1RZESD";

describe("index.html Google Analytics tag", () => {
  const html = readFileSync(join(process.cwd(), "index.html"), "utf8");
  const head = /<head>([\s\S]*)<\/head>/.exec(html)?.[1] ?? "";

  it("loads gtag.js for the measurement ID without blocking the page", () => {
    expect(head).toMatch(
      new RegExp(
        `<script\\s+async\\s+src="https://www\\.googletagmanager\\.com/gtag/js\\?id=${measurementId}"\\s*></script>`,
      ),
    );
  });

  it("configures the measurement ID, so page views are sent", () => {
    expect(head).toContain(`gtag("config", "${measurementId}")`);
  });
});
