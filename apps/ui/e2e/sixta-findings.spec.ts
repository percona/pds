import type { Page } from "@playwright/test";
import { expect, test } from "./fixtures";

// The preview server serves the built SPA only, so the control plane is stubbed
// here. What the Sixta route answers, and the History line each read writes,
// are covered by the Go tests in internal/service.
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const daysAgo = (days: number) => ago(days * 24 * 60 + 30);

const ordersProd = {
  id: "spoke-a/pds.orders-prod",
  environment: "spoke-a",
  name: "orders-prod",
  engine: "mysql",
  version: "8.4.3",
  profile: "prod",
  namespace: "pds",
  status: "ready",
  members: 3,
  cpu: 4,
  memoryGb: 16,
  storageGb: 250,
  createdAt: "2026-08-20T09:30:00Z",
  connection: {
    host: "orders-prod.pds.svc",
    port: 3306,
    username: "app",
    maskedUri: "mysql://app:••••••••@orders-prod.pds.svc:3306/orders-prod",
    secretName: "orders-prod-app-credentials",
  },
};

const detailRoute = "databases/spoke-a/pds.orders-prod";

const indexStatement = "CREATE INDEX idx_orders_customer_id ON orders (customer_id);";

const findings = [
  {
    id: "connections-near-limit",
    kind: "alert",
    title: "Connections are close to the limit",
    severity: "critical",
    detail:
      "The database used 92 percent of its allowed connections when the alert started firing.",
    recommendation:
      "Raise max_connections, or put a connection pool in front of the database so the app opens fewer.",
    object: "max_connections",
    sql: "SET GLOBAL max_connections = 500;",
    firstSeen: ago(50),
    readAt: ago(4),
  },
  {
    id: "orders-customer-scan",
    kind: "digest",
    title: "Lookups on orders scan the whole table",
    severity: "warning",
    detail: "The most frequent query filters orders by customer_id, and no index covers it.",
    recommendation:
      "Add an index on customer_id. Create it at a quiet hour: it locks writes briefly.",
    object: "orders",
    sql: indexStatement,
    firstSeen: daysAgo(3),
    readAt: ago(95),
  },
  {
    id: "orders-unused-index",
    kind: "health",
    title: "An index on orders is never used",
    severity: "info",
    detail: "idx_orders_status has not served a read since the last restart and slows every write.",
    recommendation: "Drop the index if no report or job needs it.",
    object: "idx_orders_status",
    sql: "DROP INDEX idx_orders_status ON orders;",
    firstSeen: daysAgo(12),
    readAt: ago(1500),
  },
  {
    id: "buffer-pool-small",
    kind: "health",
    title: "The buffer pool is smaller than the working set",
    severity: "info",
    detail: "Reads go to disk more often than they need to.",
    recommendation: "Raise innodb_buffer_pool_size to about 70 percent of the memory.",
    object: "innodb_buffer_pool_size",
    sql: "SET GLOBAL innodb_buffer_pool_size = 11811160064;",
    firstSeen: daysAgo(12),
    readAt: ago(1500),
  },
];

const reads = [
  {
    kind: "alert",
    engine: "mysql",
    severity: "critical",
    findingCount: 1,
    readAt: ago(4),
    report:
      "## Connections near the limit\nThe app opened **460 of 500** connections. Most were idle in `Sleep`.\n\n- Add a pool in front of the database.\n- Raise `max_connections` only after the pool is in place.\n\nSee [the MySQL manual](https://dev.mysql.com/doc/) for the variable.",
    synthesis: true,
  },
  {
    kind: "digest",
    engine: "mysql",
    severity: "warning",
    findingCount: 1,
    readAt: ago(95),
    report:
      "## Daily read\nOrders is busy. One query shape accounts for most of the time spent.\n\n```sql\nCREATE INDEX idx_orders_customer_id ON orders (customer_id);\n```\n\nCreate the index at a quiet hour.",
    synthesis: true,
  },
  {
    kind: "health",
    engine: "mysql",
    severity: "info",
    findingCount: 2,
    readAt: ago(1500),
    report: "## Health check\nTwo settings and one index stand out.",
    synthesis: true,
  },
];

const exhaustedReads = reads.map((read) =>
  read.kind === "alert"
    ? {
        ...read,
        report: "",
        synthesis: false,
        resumesAt: "2027-01-01T00:00:00Z",
        talkToSixtaUrl: "https://sixta.example/talk",
      }
    : read,
);

const longReport = `## Daily read\n${Array.from(
  { length: 3000 },
  (_, line) => `Line ${line + 1} of a very long read about orders.`,
).join("\n")}`;

const states = {
  longReport: { findings, reads: reads.map((read) => ({ ...read, report: longReport })) },
  findings: { findings, reads },
  empty: { findings: [], reads: [] },
  exhausted: { findings, reads: exhaustedReads },
} as const;

const historyEntries = [
  {
    id: "h1",
    kind: "sixta",
    at: ago(4),
    outcome: "succeeded",
    detail: "Sixta: alert diagnosis, 1 finding (critical)",
  },
  {
    id: "h2",
    kind: "sixta",
    at: ago(95),
    outcome: "succeeded",
    detail: "Sixta: daily read, 3 findings (warning)",
  },
  { id: "h3", kind: "backup", at: ago(600), outcome: "succeeded", sizeBytes: 2147483648 },
];

async function useTheme(page: Page, theme: "light" | "dark") {
  await page.addInitScript((value) => window.localStorage.setItem("pds-theme", value), theme);
}

/** Answers the detail reads, the Connections read and the Sixta route. */
async function stubDetail(
  page: Page,
  sixta: unknown,
  options: { enabled?: boolean; failSixta?: boolean } = {},
) {
  const { enabled = true } = options;
  await page.route("**/api/databases/*/*", (route) => route.fulfill({ json: ordersProd }));
  await page.route("**/api/databases/**/backups", (route) =>
    route.fulfill({ json: { backups: [] } }),
  );
  await page.route("**/api/databases/**/history", (route) =>
    route.fulfill({ json: { entries: historyEntries, truncated: false } }),
  );
  await page.route("**/api/databases/**/sixta", (route) =>
    options.failSixta
      ? route.fulfill({
          status: 502,
          json: { code: "ErrDownstream", message: "Sixta is unavailable." },
        })
      : route.fulfill({ json: sixta }),
  );
  await page.route("**/api/connections", (route) =>
    route.fulfill({
      json: {
        servicenow: { configured: false },
        assistant: { configured: false },
        cursor: { configured: false },
        sixta: { mode: "partner", state: enabled ? "enabled" : "not_connected" },
      },
    }),
  );
}

async function open(page: Page) {
  await page.setViewportSize({ width: 1440, height: 1100 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto(detailRoute);
  await expect(page.getByRole("heading", { level: 1, name: "orders-prod" })).toBeVisible();
}

test("the block shows the worst three findings and opens one in a panel", async ({
  page,
  context,
}) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await stubDetail(page, states.findings);
  await open(page);

  const block = page.getByRole("region", { name: "Sixta noticed" });
  await expect(block.getByText("Technical preview")).toBeVisible();
  await expect(block.getByRole("listitem")).toHaveCount(3);
  await expect(block).toContainText("Critical");
  await expect(block).toContainText("Seen for 3 days");
  await expect(block).toContainText("Updated 4 minutes ago");
  await expect(block).toContainText("Showing the 3 worst of 4 findings");
  await expect(block).not.toContainText("The buffer pool is smaller");
  // The block sits above the metrics.
  const blockTop = (await block.boundingBox())?.y ?? 0;
  const health = (await page.getByRole("region", { name: "Health" }).boundingBox())?.y ?? 0;
  expect(blockTop).toBeLessThan(health);

  await block.getByRole("button", { name: /See investigation: Lookups on orders/ }).click();
  const panel = page.getByRole("dialog", { name: "Lookups on orders scan the whole table" });
  await expect(panel.getByText("Add an index on customer_id.")).toBeVisible();
  await expect(panel.getByTestId("sixta-report")).toContainText("Orders is busy.");
  // The index statement is shown once in the finding and once in the report.
  await expect(panel.getByText(indexStatement)).toHaveCount(2);
  await panel.getByRole("button", { name: "Copy statement" }).first().click();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(indexStatement);
  await panel.getByRole("button", { name: "Close" }).click();
  await expect(panel).toHaveCount(0);

  await block.getByRole("button", { name: /See investigation: Connections are close/ }).click();
  const setting = page.getByRole("dialog", { name: "Connections are close to the limit" });
  await expect(setting.getByText(/^Raise max_connections, or put a connection pool/)).toBeVisible();
  await expect(setting).not.toContainText("SET GLOBAL");
  await expect(setting.getByRole("button", { name: "Copy statement" })).toHaveCount(0);
  await expect(setting.getByRole("link", { name: "the MySQL manual" })).toHaveAttribute(
    "href",
    "https://dev.mysql.com/doc/",
  );
});

test("a report over 64 KiB is cut and says so once", async ({ page }) => {
  await stubDetail(page, states.longReport);
  await open(page);

  await page.getByRole("button", { name: /See investigation: Lookups on orders/ }).click();
  const report = page.getByRole("dialog").getByTestId("sixta-report");
  await expect(report).toContainText("Line 1 of a very long read about orders.");
  await expect(report).not.toContainText("Line 3000 of a very long read about orders.");
  await expect(
    report.getByText("This report is long, so only the first part is shown."),
  ).toHaveCount(1);
});

test("an exhausted diagnosis carries one line on when full reads resume", async ({ page }) => {
  await stubDetail(page, states.exhausted);
  await open(page);

  const block = page.getByRole("region", { name: "Sixta noticed" });
  await expect(block.getByText(/Full reads resume on/)).toHaveCount(1);
  await expect(block.getByRole("link", { name: "Talk to Sixta" })).toHaveAttribute(
    "href",
    "https://sixta.example/talk",
  );
});

test("a database Sixta has not read yet says so", async ({ page }) => {
  await stubDetail(page, states.empty);
  await open(page);

  await expect(page.getByText("Sixta has not read this database yet.")).toBeVisible();
});

test("an organization that never enabled Sixta sees no block", async ({ page }) => {
  await stubDetail(page, states.empty, { enabled: false });
  await open(page);

  await expect(page.getByRole("region", { name: "Health" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Sixta noticed" })).toHaveCount(0);
});

test("a failed read shows nothing and no error", async ({ page }) => {
  await stubDetail(page, states.empty, { failSixta: true });
  await open(page);

  await expect(page.getByRole("region", { name: "Health" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Sixta noticed" })).toHaveCount(0);
  await expect(page.getByText("Sixta is unavailable.")).toHaveCount(0);
});

test("the History tab lists each Sixta read as a line", async ({ page }) => {
  await stubDetail(page, states.findings);
  await open(page);

  await page.getByRole("tab", { name: "History" }).click();

  await expect(page.getByText("Sixta: daily read, 3 findings (warning)")).toBeVisible();
  await expect(page.getByText("Sixta: alert diagnosis, 1 finding (critical)")).toBeVisible();
});

for (const theme of ["light", "dark"] as const) {
  for (const name of ["findings", "empty", "exhausted"] as const) {
    test(`the Sixta block, ${name}, in ${theme} mode`, async ({ page }) => {
      await useTheme(page, theme);
      await stubDetail(page, states[name]);
      await open(page);

      await expect(page.getByRole("region", { name: "Sixta noticed" })).toBeVisible();
      await page.screenshot({
        path: `test-results/sixta-block-${name}-${theme}.png`,
        fullPage: true,
      });
    });
  }

  test(`the Sixta panel on an index finding, in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await stubDetail(page, states.findings);
    await open(page);

    await page.getByRole("button", { name: /See investigation: Lookups on orders/ }).click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.screenshot({ path: `test-results/sixta-panel-index-${theme}.png` });
  });

  test(`the Sixta panel on a setting finding, in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await stubDetail(page, states.findings);
    await open(page);

    await page.getByRole("button", { name: /See investigation: Connections are close/ }).click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await page.screenshot({ path: `test-results/sixta-panel-setting-${theme}.png` });
  });

  test(`the shortened report line, in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await stubDetail(page, states.longReport);
    await open(page);

    await page.getByRole("button", { name: /See investigation: Lookups on orders/ }).click();
    const note = page.getByText("This report is long, so only the first part is shown.");
    await note.scrollIntoViewIfNeeded();
    await expect(note).toBeVisible();
    await page.screenshot({ path: `test-results/sixta-report-shortened-${theme}.png` });
  });

  test(`the History line, in ${theme} mode`, async ({ page }) => {
    await useTheme(page, theme);
    await stubDetail(page, states.findings);
    await open(page);

    await page.getByRole("tab", { name: "History" }).click();
    await expect(page.getByText("Sixta: daily read, 3 findings (warning)")).toBeVisible();
    await page.screenshot({ path: `test-results/sixta-history-${theme}.png`, fullPage: true });
  });
}
