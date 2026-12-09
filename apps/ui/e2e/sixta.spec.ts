import type { Page } from "@playwright/test";
import { expect, test } from "./fixtures";

type Sixta = Record<string, unknown>;

const keys = {
  servicenow: { configured: false },
  assistant: { configured: false },
  cursor: { configured: false },
};

const allowance = {
  used: 12,
  limit: 30,
  resetsAt: "2027-01-01T00:00:00Z",
  synthesis: true,
  talkToSixtaUrl: "https://sixta.example/talk",
};

const enabled: Sixta = {
  mode: "partner",
  state: "enabled",
  source: "partner",
  enabledBy: "Ada Lovelace",
  enabledAt: "2026-12-09T10:00:00Z",
  allowance,
};

const states: Record<string, Sixta> = {
  "hosted-not-connected": { mode: "partner", state: "not_connected" },
  "hosted-enabled": enabled,
  "hosted-paused": { ...enabled, state: "paused" },
  "hosted-exhausted": { ...enabled, allowance: { ...allowance, used: 30, synthesis: false } },
  "self-hosted-paste": { mode: "paste", state: "not_connected" },
  "self-hosted-connected": {
    mode: "paste",
    state: "enabled",
    source: "pasted",
    enabledBy: "Ada Lovelace",
    enabledAt: "2026-12-09T10:00:00Z",
    allowance,
  },
};

async function useTheme(page: Page, theme: "light" | "dark") {
  await page.addInitScript((value) => window.localStorage.setItem("pds-theme", value), theme);
}

/**
 * Answers the Connections page the way the control plane does with the sixta
 * flag on: every write returns the new state, and the next read shows it.
 */
async function stubSixta(page: Page, initial: Sixta, role: "admin" | "user" = "admin") {
  let sixta = initial;
  const writes: string[] = [];
  await page.route("**/api/auth/session", (route) =>
    route.fulfill({
      json: { username: "acme", user: "Ada Lovelace", organization: "Acme", team: "default", role },
    }),
  );
  await page.route("**/api/connections", (route) => route.fulfill({ json: { ...keys, sixta } }));
  await page.route("**/api/connections/sixta**", (route) => {
    const request = route.request();
    const action = new URL(request.url()).pathname.split("/").pop();
    writes.push(`${request.method()} ${action}`);
    const next: Record<string, string> = {
      enable: "enabled",
      pause: "paused",
      resume: "enabled",
      disable: "disabled",
    };
    if (request.method() === "DELETE") {
      sixta = { mode: "paste", state: "not_connected" };
    } else if (action === "token") {
      sixta = states["self-hosted-connected"];
    } else if (action && next[action]) {
      sixta = { ...enabled, state: next[action] };
    }

    return route.fulfill({ json: sixta });
  });

  return writes;
}

test("an admin enables, pauses and disables Sixta against a stubbed API", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  const writes = await stubSixta(page, states["hosted-not-connected"]);

  await page.goto("connectors");

  const card = page.getByRole("region", { name: "Sixta" });
  await expect(card.getByText("Technical preview")).toBeVisible();
  await expect(card.getByText("Not connected")).toBeVisible();

  await card.getByRole("button", { name: "Enable" }).click();
  const enable = page.getByRole("dialog", { name: "Enable Sixta" });
  await expect(enable).toContainText("No row data, statement values or credentials leave");
  expect(writes).toEqual([]);
  await enable.getByRole("button", { name: "Enable" }).click();
  await expect(card.getByText("Enabled", { exact: true })).toBeVisible();
  await expect(card).toContainText("Sixta reads: 12 of 30 this month");

  await card.getByRole("button", { name: "Pause" }).click();
  await expect(card.getByText("Paused", { exact: true })).toBeVisible();
  await expect(card.getByRole("button", { name: "Resume" })).toBeVisible();

  await card.getByRole("button", { name: "Disable" }).click();
  const disable = page.getByRole("dialog", { name: "Disable Sixta" });
  await expect(disable).toContainText("The Sixta findings stored in PDS are deleted.");
  await disable.getByRole("button", { name: "Disable" }).click();
  await expect(card.getByText("Disabled", { exact: true })).toBeVisible();

  expect(writes).toEqual(["POST enable", "POST pause", "POST disable"]);
});

test("a self-hosted admin pastes a token and disconnects", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  const writes = await stubSixta(page, states["self-hosted-paste"]);

  await page.goto("connectors");

  const card = page.getByRole("region", { name: "Sixta" });
  await expect(card.getByRole("button", { name: "Enable" })).toHaveCount(0);
  const field = card.getByLabel("Sixta token");
  await expect(field).toHaveAttribute("type", "password");
  await field.fill("sx-test-token");
  await card.getByRole("button", { name: "Connect" }).click();
  await expect(card.getByText("Enabled", { exact: true })).toBeVisible();
  await expect(card.getByLabel("Sixta token")).toHaveCount(0);
  await expect(card).not.toContainText("sx-test-token");

  await card.getByRole("button", { name: "Disconnect" }).click();
  await page
    .getByRole("dialog", { name: "Disconnect Sixta" })
    .getByRole("button", { name: "Disconnect" })
    .click();
  await expect(card.getByText("Not connected")).toBeVisible();
  expect(writes).toEqual(["PUT token", "DELETE sixta"]);
});

for (const theme of ["light", "dark"] as const) {
  for (const [name, state] of Object.entries(states)) {
    test(`the Sixta card, ${name}, in ${theme} mode`, async ({ page }) => {
      await useTheme(page, theme);
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.setViewportSize({ width: 1440, height: 1000 });
      await stubSixta(page, state);

      await page.goto("connectors");

      await expect(page.getByRole("region", { name: "Sixta" })).toBeVisible();
      await page.screenshot({ path: `test-results/sixta-${name}-${theme}.png`, fullPage: true });
    });
  }
}

test("a member sees the Sixta state and no controls", async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 });
  await stubSixta(page, enabled, "user");

  await page.goto("connectors");

  const card = page.getByRole("region", { name: "Sixta" });
  await expect(card).toContainText("Sixta reads: 12 of 30 this month");
  await expect(card.getByRole("button")).toHaveCount(0);
});
