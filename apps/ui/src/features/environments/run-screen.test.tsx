import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithProviders } from "@/test/utils";
import { RunScreen, showsRunScreen } from "./run-screen";
import type { Environment, Provisioning } from "./types";

const phases = [
  "Creating network and Kubernetes cluster",
  "Connecting to the environment",
  "Installing PDS",
  "Finishing",
];

function provisioning(overrides: Partial<Provisioning> = {}): Provisioning {
  return {
    run: { id: 7, kind: "create", status: "running", startedAt: "2026-11-20T10:00:00Z" },
    progress: "in_progress",
    phases: [
      { name: phases[0], status: "succeeded" },
      { name: phases[1], status: "running" },
      { name: phases[2], status: "pending" },
      { name: phases[3], status: "pending" },
    ],
    ...overrides,
  };
}

function environment(run: Provisioning): Environment & { provisioning: Provisioning } {
  return {
    name: "orders",
    status: "pending",
    origin: "managed",
    state: "creating",
    connectionId: "cc_1",
    region: "eu-west-1",
    provisioning: run,
  };
}

function renderRun(run: Provisioning) {
  return renderWithProviders(
    <RunScreen environment={environment(run)} account="payments" accountUnreachable={false} />,
  );
}

afterEach(() => vi.unstubAllGlobals());

describe("RunScreen", () => {
  it("titles a create and lists its four phases, each with its words and steps", async () => {
    const user = userEvent.setup();
    renderRun(provisioning());

    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Creating orders");
    expect(screen.getByText(/In AWS account/)).toHaveTextContent(
      "In AWS account payments, region eu-west-1",
    );
    expect(
      screen.getByText("You can leave this page. The run goes on without it."),
    ).toBeInTheDocument();
    const list = screen.getByRole("list", { name: "Create progress" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(4);
    expect(rows[0]).toHaveTextContent("Creating network and Kubernetes cluster");
    expect(rows[0]).toHaveTextContent("Done");
    expect(rows[1]).toHaveTextContent("Running");
    expect(rows[2]).toHaveTextContent("Waiting");

    await user.click(within(rows[0]).getByRole("button", { expanded: false }));
    expect(rows[0]).toHaveTextContent("Create the bucket for backups");
    expect(screen.getByText(/tries again by itself up to five times/)).toBeInTheDocument();
  });

  it("says what AWS refused and retries only on request", async () => {
    const fetchMock = vi.fn((input: RequestInfo | URL) => {
      if (String(input).endsWith("/retry")) {
        return Promise.resolve(
          new Response(JSON.stringify({ run: { id: 7 }, provisioning: {} }), {
            status: 202,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }

      return Promise.resolve(new Response(JSON.stringify({}), { status: 404 }));
    });
    vi.stubGlobal("fetch", fetchMock);
    const user = userEvent.setup();

    renderRun(
      provisioning({
        run: { id: 7, kind: "create", status: "failed", startedAt: "2026-11-20T10:00:00Z" },
        progress: "failed",
        phases: [{ name: phases[0], status: "failed" }],
        failure: {
          sentence:
            "AWS account payments has no room for another VPC in eu-west-1. Ask AWS to raise the quota, then retry.",
          action: "retry",
          refusal: {
            reason: "quota",
            service: "vpc",
            item: "VPCs per Region",
            region: "eu-west-1",
          },
        },
      }),
    );

    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Could not create orders");
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("has no room for another VPC");
    expect(alert).toHaveTextContent("What AWS refusedA quota was reached");
    expect(alert).toHaveTextContent("QuotaVPCs per Region");
    expect(screen.getByRole("button", { name: "Contact support" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete environment" })).toBeInTheDocument();
    expect(
      screen.getByText("Retry runs only the step that failed. Nothing before it runs again."),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Retry" }));

    await waitFor(() =>
      expect(fetchMock.mock.calls.map(([path]) => String(path))).toContain(
        "/api/environments/orders/runs/7/retry",
      ),
    );
  });

  it("waits on an AWS account it cannot use, with the way to fix it", () => {
    renderRun(
      provisioning({
        progress: "waiting",
        phases: [{ name: phases[0], status: "waiting" }],
      }),
    );

    expect(screen.getByRole("status")).toHaveTextContent("Waiting for the AWS connection");
    expect(screen.getByRole("link", { name: "Fix the AWS account" })).toHaveAttribute(
      "href",
      "/environments?fix=cc_1#aws-accounts",
    );
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  });

  it("shows a delete as one line with its steps behind a disclosure", () => {
    renderRun(
      provisioning({
        run: { id: 9, kind: "delete", status: "running", startedAt: "2026-11-20T10:00:00Z" },
        phases: [],
      }),
    );

    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Deleting orders");
    expect(
      screen.getByText("Deleting the environment and what PDS built in AWS."),
    ).toBeInTheDocument();
    expect(screen.getByText("What deleting does, in order")).toBeInTheDocument();
  });

  it("names what a blocked delete left behind and offers no second delete", () => {
    renderRun(
      provisioning({
        run: { id: 9, kind: "delete", status: "failed", startedAt: "2026-11-20T10:00:00Z" },
        progress: "blocked",
        phases: [],
        failure: {
          sentence: "Delete blocked. Volume vol-1 is still in your account. Retry.",
          action: "retry",
        },
      }),
    );

    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Could not delete orders");
    expect(screen.getByRole("alert")).toHaveTextContent("Delete blocked. Volume vol-1");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete environment" })).not.toBeInTheDocument();
    expect(
      screen.getByText("Retry looks again for what is still in your AWS account."),
    ).toBeInTheDocument();
  });
});

describe("showsRunScreen", () => {
  it("takes over the page for a create, rebuild or delete until it is done", () => {
    expect(showsRunScreen(environment(provisioning()))).toBe(true);
    expect(showsRunScreen(environment(provisioning({ progress: "ready" })))).toBe(false);
    expect(
      showsRunScreen(
        environment(
          provisioning({
            run: { id: 1, kind: "upgrade_pds", status: "running", startedAt: "" },
          }),
        ),
      ),
    ).toBe(false);
  });
});
