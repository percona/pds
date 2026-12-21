import { describe, expect, it } from "vitest";
import { renderPage } from "../entry-server";
import { pageById } from "../lib/pages";

function textOf(html: string): string {
  const doc = new DOMParser().parseFromString(`<body>${html}</body>`, "text/html");
  return (doc.body.textContent ?? "").replace(/\s+/g, " ");
}

describe("PDS for Slack: data handling", () => {
  const page = pageById("slack");
  const text = textOf(renderPage(page));

  it("lives at its own address", () => {
    expect(page.path).toBe("/slack-data-handling/");
  });

  it("states the model, retention, tenancy, residency and no training", () => {
    expect(text).toContain("your own model provider and your own key");
    expect(text).toContain("24 hours");
    expect(text).toContain("one Slack workspace");
    expect(text).toContain("region where the Percona-hosted control plane runs");
    expect(text).toContain("never used to train");
  });

  it("says what PDS never reads", () => {
    expect(text).toContain("never reads your Slack history");
  });
});
