import { describe, expect, it } from "vitest";
import { markModuleScriptsEssential } from "@/lib/osano-essential";

describe("markModuleScriptsEssential", () => {
  it("marks the built entry script essential to Osano", () => {
    const html = `<script type="module" crossorigin src="/assets/index-abc.js"></script>`;
    expect(markModuleScriptsEssential(html)).toBe(
      `<script type="module" data-osano="ESSENTIAL" crossorigin src="/assets/index-abc.js"></script>`,
    );
  });

  it("leaves classic scripts alone, so Osano still holds back the tags it should", () => {
    const html = `<script async src="https://www.googletagmanager.com/gtm.js?id=GTM-K3V6CLX8"></script>`;
    expect(markModuleScriptsEssential(html)).toBe(html);
  });

  it("does not mark a script twice", () => {
    const html = `<script type="module" data-osano="ESSENTIAL" src="/src/main.tsx"></script>`;
    expect(markModuleScriptsEssential(html)).toBe(html);
  });
});
