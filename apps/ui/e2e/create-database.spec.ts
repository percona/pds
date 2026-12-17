import { expect, spokeA, stubHub, test } from "./fixtures";
import type { Page } from "@playwright/test";

// The preview server serves the built SPA only, so the adapter is stubbed here.
// The adapter side is covered by Go tests in internal/api.
const provisioning = {
  id: "spoke-a/pds.orders-dev",
  environment: "spoke-a",
  name: "orders-dev",
  engine: "mysql",
  profile: "prod",
  namespace: "pds",
  status: "provisioning",
  message: "Waiting for volume orders-dev-pvc to bind",
  members: 3,
  cpu: 4,
  memoryGb: 16,
  storageGb: 250,
};

const uri = "mysql://app:s3cret@orders-dev.pds.svc:3306/orders-dev";
/** What the card shows: the password is masked, the copy button carries it. */
const maskedUri = "mysql://app:••••••••@orders-dev.pds.svc:3306/orders-dev";

const ready = {
  ...provisioning,
  status: "ready",
  message: "Environment is ready",
  connection: {
    host: "orders-dev.pds.svc",
    port: 3306,
    username: "app",
    maskedUri,
  },
};

const failed = {
  ...provisioning,
  status: "failed",
  message: "No node has enough memory for 3 members.",
};

async function stubDatabases(page: Page, states: unknown[]) {
  await page.route("**/api/databases", (route) =>
    route.fulfill({ status: 201, json: provisioning }),
  );

  let call = 0;
  await page.route("**/api/databases/*/*", (route) => {
    const state = states[Math.min(call, states.length - 1)];
    call += 1;

    return route.fulfill({ json: state as Record<string, unknown> });
  });
}

async function useTheme(page: Page, theme: "light" | "dark") {
  await page.addInitScript((value) => window.localStorage.setItem("pds-theme", value), theme);
}

test("create a database and land on connect", async ({ page }) => {
  await stubDatabases(page, [ready]);

  await page.goto("environments/spoke-a");
  await page.getByRole("link", { name: "Create database" }).click();

  await expect(page.getByRole("heading", { level: 1, name: "Create database" })).toBeVisible();
  await expect(page.getByTestId("profile-card-dev")).toContainText("1 member, on-demand backups");
  await expect(page.getByTestId("profile-card-prod")).toContainText("3 members, HA, daily backups");

  const submit = page.getByRole("button", { name: "Create database" });
  await expect(submit).toBeDisabled();

  await page.getByTestId("profile-card-prod").click();
  await page.getByLabel("Name").fill("orders-dev");
  await expect(submit).toBeEnabled();
  await submit.click();

  await expect(page.getByText("Usually 6 to 12 minutes")).toBeVisible();
  await expect(page.getByTestId("provisioning-step-volumes")).toContainText("Creating volumes");

  // The screen waits for the next status poll, which runs every five seconds.
  // Once the connection is published the Overview opens on Connect.
  await expect(page.getByRole("button", { name: "From your laptop" })).toHaveAttribute(
    "aria-pressed",
    "true",
    { timeout: 15_000 },
  );
  await expect(page.getByRole("heading", { level: 1, name: "orders-dev" })).toBeVisible();
  await expect(page.getByText(/Run these in a terminal where kubectl reaches/)).toBeVisible();
  await expect(page.getByText("1. Point kubectl at the Kubernetes cluster")).toBeVisible();
  await expect(page.getByText("mysql -h 127.0.0.1 -P '3306' -u 'app' -p")).toBeVisible();
  await expect(page.getByText(uri)).toHaveCount(0);
});

test("a provisioning step expands to its last operator event", async ({ page }) => {
  await stubDatabases(page, [provisioning]);

  await page.goto("databases/spoke-a/pds.orders-dev");

  const step = page.getByTestId("provisioning-step-volumes");
  await step.getByRole("button").click();

  await expect(step).toContainText("Waiting for volume orders-dev-pvc to bind");
});

test("a create the operator might still recover stays on screen", async ({ page }) => {
  await stubDatabases(page, [failed]);

  await page.goto("databases/spoke-a/pds.orders-dev");

  await expect(page.getByText("Usually 6 to 12 minutes")).toBeVisible();
  await expect(page.getByRole("heading", { level: 1 })).toContainText("Creating orders-dev");
  await expect(page.getByRole("button", { name: "Try again" })).toHaveCount(0);
});

test("a failed create names the step and offers support", async ({ page }) => {
  await stubDatabases(page, [failed]);
  // The signed-in fixture answers an unstubbed read with 501, and that is how
  // the console learns support is not connected. A ticket list keeps this
  // failure on the ticket path.
  await page.route(/\/api\/support\/tickets(\?.*)?$/, (route) =>
    route.fulfill({ json: { tickets: [] } }),
  );

  // A failed status has to hold before the screen reports it, so that window is
  // moved through rather than waited out. It matches failureSettleMs.
  await page.clock.install();
  await page.goto("databases/spoke-a/pds.orders-dev");

  await expect(page.getByText("Usually 6 to 12 minutes")).toBeVisible();
  await page.clock.fastForward(30_000);

  await expect(page.getByRole("heading", { level: 1 })).toContainText(
    "Could not create orders-dev",
  );
  await expect(page.getByText("Starting database failed.")).toBeVisible();
  await expect(page.getByText("No node has enough memory for 3 members.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Try again" })).toBeVisible();

  await page.getByRole("button", { name: "Contact support" }).click();

  await expect(page.getByRole("dialog")).toBeVisible();
  await expect(page.getByLabel("Subject")).toHaveValue("Cannot create database orders-dev");
  await expect(page.getByLabel("Description")).toContainText("Environment: spoke-a");
  await expect(page.getByLabel("Description")).not.toContainText("mysql://");
});

test("the create form shows what the database adds each month and follows profile and access", async ({
  page,
}) => {
  await stubHub(page, [{ ...spokeA, origin: "managed", state: "ready", region: "us-west-2" }]);
  await page.goto("environments/spoke-a/new");

  const estimate = page.getByRole("region", { name: "What this database adds each month" });
  await expect(estimate).toContainText("About $19.85 a month");

  await page.getByTestId("profile-card-staging").click();
  await expect(estimate).toContainText("About $42.25 a month");

  await page.getByRole("radio", { name: "Public" }).check({ force: true });
  await expect(estimate).toContainText("About $49.55 a month");
  await expect(estimate).toContainText("Public IPv4 addresses");
});

const mebibyte = 1024 * 1024;

/** Three m6i.xlarge nodes with what the platform and one database already request. */
const threeBusyNodes = {
  at: "2026-09-08T12:00:00Z",
  nodes: Array.from({ length: 3 }, () => ({
    instanceType: "m6i.xlarge",
    region: "us-west-2",
    allocatableCpuMillis: 3920,
    allocatableMemoryBytes: 14867 * mebibyte,
    requestedCpuMillis: 1300,
    requestedMemoryBytes: 1500 * mebibyte,
  })),
};

test("the create form warns when the profile will not fit, and still lets the database be created", async ({
  page,
}) => {
  await stubHub(page, [
    { ...spokeA, origin: "managed", state: "ready", region: "us-west-2", capacity: threeBusyNodes },
  ]);
  await stubDatabases(page, [provisioning]);
  await page.goto("environments/spoke-a/new");

  const warning = page.getByRole("status");
  await expect(warning).toHaveCount(0);

  await page.getByTestId("profile-card-staging").click();
  await expect(warning).toHaveCount(0);

  await page.getByTestId("profile-card-prod").click();
  await expect(warning).toContainText(
    "This database will not fit on the environment's current nodes. It stays pending until nodes are added.",
  );
  await expect(warning).toContainText("more vCPU");

  await page.getByLabel("Name").fill("orders-dev");
  await expect(page.getByRole("button", { name: "Create database" })).toBeEnabled();
  await page.getByRole("button", { name: "Create database" }).click();
  await expect(page).toHaveURL(/databases\/spoke-a\/pds\.orders-dev/);
});

for (const theme of ["light", "dark"] as const) {
  test(`the fit warning renders in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await stubHub(page, [
      {
        ...spokeA,
        origin: "managed",
        state: "ready",
        region: "us-west-2",
        capacity: threeBusyNodes,
      },
    ]);

    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });

    await page.goto("environments/spoke-a/new");
    await page.getByLabel("Name").fill("orders-dev");
    await page.getByTestId("profile-card-prod").click();
    await expect(page.getByRole("status")).toContainText("will not fit");
    await expect(page.getByText("About $78.25 a month")).toBeVisible();
    await expect(page.locator("html")).toHaveClass(theme === "dark" ? /dark/ : /^(?!.*dark).*$/);
    await page.screenshot({
      path: `test-results/create-database-no-fit-${theme}.png`,
      fullPage: true,
    });
  });
}

test("the estimate says what it cannot price for an environment with no known region", async ({
  page,
}) => {
  await page.goto("environments/spoke-a/new");

  const estimate = page.getByRole("region", { name: "What this database adds each month" });
  await expect(estimate).toContainText("does not know which AWS region");
  await expect(estimate).not.toContainText("About $");
});

test("create offers MySQL, PostgreSQL and MongoDB", async ({ page }) => {
  await page.route("**/api/support/tickets", (route) => route.fulfill({ json: { tickets: [] } }));
  await page.goto("environments/spoke-a/new");

  await expect(page.getByTestId("engine-card-mysql")).toBeVisible();
  await expect(page.getByTestId("engine-card-postgresql")).toBeVisible();
  await expect(page.getByTestId("engine-card-mongodb")).toBeVisible();
  await expect(page.getByTestId(/^engine-card-/)).toHaveCount(3);

  await page.getByTestId("engine-card-postgresql").click();
  await page.getByLabel("Name").fill("reports-dev");
  await expect(page.getByRole("radio", { name: /PostgreSQL/ })).toBeChecked();
});

for (const theme of ["light", "dark"] as const) {
  test(`the create flow renders in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await stubHub(page, [{ ...spokeA, origin: "managed", state: "ready", region: "us-west-2" }]);
    await stubDatabases(page, [provisioning]);

    // Reduced motion collapses the entry fade, so the screenshot catches the
    // settled screen instead of a frame partway through it.
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1440, height: 900 });

    await page.goto("environments/spoke-a/new");
    await page.getByLabel("Name").fill("orders-dev");
    await page.getByTestId("profile-card-staging").click();
    await page.getByRole("radio", { name: "Public" }).check({ force: true });
    await page.getByRole("button", { name: "Advanced" }).click();
    await expect(page.getByText("About $49.55 a month")).toBeVisible();
    await expect(page.getByLabel("CPU cores")).toBeVisible();
    await expect(page.locator("html")).toHaveClass(theme === "dark" ? /dark/ : /^(?!.*dark).*$/);
    await page.screenshot({ path: `test-results/create-database-${theme}.png`, fullPage: true });

    await page.goto("databases/spoke-a/pds.orders-dev");
    await expect(page.getByText("Usually 6 to 12 minutes")).toBeVisible();
    await page.screenshot({ path: `test-results/provisioning-${theme}.png`, fullPage: true });
  });
}
