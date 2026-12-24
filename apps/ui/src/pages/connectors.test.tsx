import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ConnectorsPage } from "@/pages/connectors";
import { renderWithProviders } from "@/test/utils";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

function stubConsole(role: "admin" | "user") {
  vi.stubGlobal(
    "fetch",
    vi.fn((input: string) => {
      const answers: Record<string, unknown> = {
        "/api/auth/session": { username: "ada", organization: "Acme", role },
        "/api/connections": {},
        "/api/slack/connection": { available: true, connected: false },
      };

      return Promise.resolve(
        new Response(JSON.stringify(answers[String(input)] ?? {}), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      );
    }),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("ConnectorsPage", () => {
  it("opens on General and gives an admin a Slack tab", async () => {
    stubConsole("admin");
    renderWithProviders(<ConnectorsPage />, { route: "/connectors" });

    expect(await screen.findByRole("tab", { name: "General" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(await screen.findByTestId("connection-assistant")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Add to Slack" })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("tab", { name: "Slack" }));

    expect(await screen.findByRole("button", { name: "Add to Slack" })).toBeVisible();
  });

  it("stays on the Slack tab after a finished install", async () => {
    stubConsole("admin");
    renderWithProviders(<ConnectorsPage />, {
      route: "/connectors?tab=slack&slack=connected",
    });

    expect(await screen.findByRole("button", { name: "Add to Slack" })).toBeVisible();
    expect(toast.success).toHaveBeenCalledWith("Slack connected");
    expect(screen.getByRole("tab", { name: "Slack" })).toHaveAttribute("aria-selected", "true");
  });

  it("shows a user the keys alone, even on the Slack address", async () => {
    stubConsole("user");
    renderWithProviders(<ConnectorsPage />, { route: "/connectors?tab=slack" });

    expect(await screen.findByTestId("connection-assistant")).toBeVisible();
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add to Slack" })).not.toBeInTheDocument();
  });
});
