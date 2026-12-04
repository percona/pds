import { expect, test } from "./fixtures";
import type { Page } from "@playwright/test";

// The preview server serves the built SPA only, so the adapter is stubbed here.
// The email itself is covered by Go tests in internal/api and internal/client/ses.

async function useTheme(page: Page, theme: "light" | "dark") {
  await page.addInitScript((value) => window.localStorage.setItem("pds-theme", value), theme);
}

/** A control plane that emails feedback, recording each message it is sent. */
async function stubFeedback(page: Page, available = true) {
  const sent: unknown[] = [];
  await page.route("**/api/feedback*", (route) => {
    if (route.request().method() === "POST") {
      sent.push(route.request().postDataJSON());

      return route.fulfill({ status: 204, body: "" });
    }

    return route.fulfill({ json: { available, address: "pds@percona.com" } });
  });

  return sent;
}

test("feedback is sent from the sidebar with the page it was written on", async ({ page }) => {
  const sent = await stubFeedback(page);
  await page.goto("environments");

  await page.getByRole("button", { name: "Send feedback" }).click();
  await page.getByLabel("Message").fill("Connecting an environment was quick.");
  await page.getByRole("button", { name: "Send", exact: true }).click();

  await expect(page.getByRole("dialog")).toBeHidden();
  await expect(page.getByText("Feedback sent")).toBeVisible();
  expect(sent).toEqual([
    { message: "Connecting an environment was quick.", page: "/environments" },
  ]);
});

test("a control plane without email offers the address", async ({ page }) => {
  await stubFeedback(page, false);
  await page.goto("environments");

  await page.getByRole("button", { name: "Send feedback" }).click();

  await expect(page.getByRole("link", { name: "pds@percona.com" })).toHaveAttribute(
    "href",
    "mailto:pds@percona.com",
  );
});

for (const theme of ["light", "dark"] as const) {
  test(`the feedback dialog renders in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await stubFeedback(page);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });

    await page.goto("environments");
    await expect(page.locator("html")).toHaveClass(theme === "dark" ? /dark/ : /^(?!.*dark).*$/);
    await page.screenshot({ path: `test-results/feedback-sidebar-${theme}.png`, fullPage: true });

    await page.getByRole("button", { name: "Send feedback" }).click();
    await page.getByLabel("Message").fill("Connecting an environment was quick.");
    await page.screenshot({ path: `test-results/feedback-dialog-${theme}.png`, fullPage: true });
  });
}
