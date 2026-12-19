import type { Page } from "@playwright/test";
import { expect, test } from "./fixtures";

async function useTheme(page: Page, theme: "light" | "dark") {
  await page.addInitScript((value) => window.localStorage.setItem("pds-theme", value), theme);
}

async function stubSlack(page: Page, status: Record<string, unknown>) {
  await page.route("**/api/auth/session", (route) =>
    route.fulfill({
      json: {
        username: "acme",
        user: "Ada Lovelace",
        organization: "Acme",
        team: "default",
        role: "admin",
      },
    }),
  );
  await page.route("**/api/slack/connection", (route) => route.fulfill({ json: status }));
  await page.route("**/api/slack/mappings", (route) =>
    route.fulfill({
      json: {
        events: [
          "alert_critical",
          "alert_warning",
          "backup_failed",
          "restore_failed",
          "stopped_reporting",
        ],
        defaultEvents: ["alert_critical", "backup_failed", "restore_failed", "stopped_reporting"],
        teams: [
          {
            teamId: 1,
            teamName: "payments",
            channelId: "G0OPS",
            channelName: "ops",
            private: true,
            events: ["alert_critical", "backup_failed", "stopped_reporting"],
          },
          { teamId: 2, teamName: "search" },
        ],
      },
    }),
  );
  await page.route("**/api/slack/channels", (route) =>
    route.fulfill({
      json: [
        { id: "C0ALERTS", name: "alerts" },
        { id: "G0OPS", name: "ops", private: true },
      ],
    }),
  );
}

const connected = {
  available: true,
  connected: true,
  workspaceName: "Acme Corp",
  installedBy: "Ada Lovelace",
  installedAt: "2026-05-01T12:00:00Z",
};

for (const theme of ["light", "dark"] as const) {
  test(`an admin adds Slack in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });
    await stubSlack(page, { available: true, connected: false });

    await page.goto("slack");

    await expect(page.getByRole("button", { name: "Add to Slack" })).toBeVisible();
    await page.screenshot({ path: `test-results/slack-add-${theme}.png`, fullPage: true });
  });

  test(`an admin sees the connected workspace in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });
    await stubSlack(page, connected);

    await page.goto("slack");

    await expect(page.getByText("Acme Corp")).toBeVisible();
    await expect(page.getByRole("button", { name: "Disconnect" })).toBeVisible();
    await page.screenshot({ path: `test-results/slack-connected-${theme}.png`, fullPage: true });
  });

  test(`an admin maps a team to a channel in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });
    await stubSlack(page, connected);

    await page.goto("slack");

    const team = page.getByRole("listitem").filter({ hasText: "search" });
    await expect(team.getByText("No channel")).toBeVisible();
    await page.screenshot({ path: `test-results/slack-channels-${theme}.png`, fullPage: true });

    await team.getByRole("button", { name: "Map channel" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByText(/\/invite @PDS/)).toBeVisible();
    await expect(dialog.getByRole("checkbox", { name: "Warnings" })).not.toBeChecked();
    await page.screenshot({ path: `test-results/slack-map-${theme}.png`, fullPage: true });
  });

  test(`an admin sees a broken connection and can reconnect in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });
    await stubSlack(page, { ...connected, broken: true });

    await page.goto("slack");

    await expect(page.getByRole("alert")).toContainText(
      "Slack stopped responding to PDS. Reconnect Slack.",
    );
    await expect(page.getByRole("button", { name: "Reconnect" })).toBeVisible();
    await page.screenshot({ path: `test-results/slack-broken-${theme}.png`, fullPage: true });
  });

  test(`an admin is told the workspace is taken in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });
    await stubSlack(page, { available: true, connected: false });

    await page.goto("slack?slack=taken");

    await expect(page.getByRole("alert")).toContainText(
      "already connected to another organization",
    );
    await page.screenshot({ path: `test-results/slack-taken-${theme}.png`, fullPage: true });
  });

  test(`a self-hosted admin sees why Slack is missing in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });
    await stubSlack(page, { available: false, reason: "not_configured", connected: false });

    await page.goto("slack");

    await expect(page.getByText(/no Slack app yet/)).toBeVisible();
    await page.screenshot({ path: `test-results/slack-missing-${theme}.png`, fullPage: true });
  });
}
