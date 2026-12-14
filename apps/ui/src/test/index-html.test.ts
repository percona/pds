import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

describe("index.html", () => {
  const html = readFileSync(join(process.cwd(), "index.html"), "utf8");
  const head = /<head>([\s\S]*)<\/head>/.exec(html)?.[1] ?? "";

  it("tells search engines not to index the console", () => {
    expect(head).toMatch(/<meta\s+name="robots"\s+content="noindex[^"]*"\s*\/>/);
  });
});
