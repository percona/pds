import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SlackConnection } from "@/features/slack";
import { visit } from "@/lib/visit";
import { renderWithProviders } from "@/test/utils";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("@/lib/visit", () => ({ visit: vi.fn() }));

function jsonResponse(body: unknown, status = 200) {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: status === 204 ? undefined : { "Content-Type": "application/json" },
  });
}

type Status = Record<string, unknown>;

function stubSlack(initial: Status, role = "admin") {
  let status = initial;
  const fetchMock = vi.fn((input: string, init?: RequestInit) => {
    const path = String(input);
    const method = init?.method ?? "GET";

    if (path === "/api/auth/session") {
      return Promise.resolve(
        jsonResponse({ username: "ada", user: "Ada", organization: "Acme", team: "default", role }),
      );
    }
    if (path === "/api/slack/connection" && method === "GET") {
      return Promise.resolve(jsonResponse(status));
    }
    if (path === "/api/slack/connection" && method === "DELETE") {
      status = { available: true, connected: false };
      return Promise.resolve(jsonResponse(undefined, 204));
    }
    if (path === "/api/slack/install" && method === "POST") {
      return Promise.resolve(jsonResponse({ url: "https://slack.com/oauth/v2/authorize?state=s" }));
    }

    return Promise.resolve(jsonResponse({ code: "ErrNotFound", message: "missing" }, 404));
  });
  vi.stubGlobal("fetch", fetchMock);

  return fetchMock;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

const ready = { available: true, connected: false };
const connected = {
  available: true,
  connected: true,
  workspaceName: "Acme Corp",
  installedBy: "Ada",
  installedAt: "2026-05-01T12:00:00Z",
};

describe("SlackConnection", () => {
  it("offers Add to Slack to an admin and sends the browser to Slack", async () => {
    const user = userEvent.setup();
    stubSlack(ready);
    renderWithProviders(<SlackConnection />);

    await user.click(await screen.findByRole("button", { name: "Add to Slack" }));

    await waitFor(() =>
      expect(visit).toHaveBeenCalledWith("https://slack.com/oauth/v2/authorize?state=s"),
    );
  });

  it("summarizes how Slack data is handled and links the public page", async () => {
    stubSlack(ready);
    renderWithProviders(<SlackConnection />);

    const link = await screen.findByRole("link", { name: "PDS for Slack: data handling" });

    expect(link).toHaveAttribute("href", "https://pds.percona.com/slack-data-handling/");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link.closest("p")).toHaveTextContent(
      "Your messages go to your own model provider and key and are kept for 24 hours.",
    );
  });

  it("tells a self-hosted admin there is no Slack app yet", async () => {
    stubSlack({ available: false, reason: "not_configured", connected: false });
    renderWithProviders(<SlackConnection selfHosted />);

    expect(await screen.findByText(/no Slack app yet/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Add to Slack" })).not.toBeInTheDocument();
  });

  it("tells a self-hosted admin Slack is turned off", async () => {
    stubSlack({ available: false, reason: "off", connected: false });
    renderWithProviders(<SlackConnection selfHosted />);

    expect(await screen.findByText(/Slack is turned off on this control plane/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Add to Slack" })).not.toBeInTheDocument();
  });

  it("sends a hosted admin to Percona support whatever the reason", async () => {
    stubSlack({ available: false, reason: "off", connected: false });
    renderWithProviders(<SlackConnection selfHosted={false} />);

    expect(await screen.findByText("Contact Percona support.")).toBeVisible();
    expect(screen.queryByText(/turned off/)).not.toBeInTheDocument();
  });

  it("shows who connected the workspace and when", async () => {
    stubSlack(connected);
    renderWithProviders(<SlackConnection />);

    expect(await screen.findByText("Acme Corp")).toBeVisible();
    expect(screen.getByText("Connected")).toBeVisible();
    expect(screen.getByText(/Ada/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Add to Slack" })).not.toBeInTheDocument();
  });

  it("disconnects after the admin confirms", async () => {
    const user = userEvent.setup();
    const fetchMock = stubSlack(connected);
    renderWithProviders(<SlackConnection />);

    await user.click(await screen.findByRole("button", { name: "Disconnect" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/PDS revokes its access to Acme Corp in Slack/)).toBeVisible();
    await user.click(within(dialog).getByRole("button", { name: "Disconnect" }));

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/slack/connection",
        expect.objectContaining({ method: "DELETE" }),
      ),
    );
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Slack disconnected"));
    expect(await screen.findByRole("button", { name: "Add to Slack" })).toBeVisible();
  });

  it("says when the connection was not saved", async () => {
    stubSlack(ready);
    renderWithProviders(<SlackConnection />, { route: "/connectors?tab=slack&slack=not_saved" });

    expect(
      await screen.findByText("The Slack connection was not saved. Start again from the console."),
    ).toBeVisible();
  });

  it("says when the workspace belongs to another organization", async () => {
    stubSlack(ready);
    renderWithProviders(<SlackConnection />, { route: "/connectors?tab=slack&slack=taken" });

    expect(
      await screen.findByText(
        "This Slack workspace is already connected to another organization. Disconnect it there first.",
      ),
    ).toBeVisible();
  });

  it("confirms a finished install with a toast", async () => {
    stubSlack(connected);
    renderWithProviders(<SlackConnection />, { route: "/connectors?tab=slack&slack=connected" });

    await screen.findByText("Acme Corp");
    expect(toast.success).toHaveBeenCalledWith("Slack connected");
  });

  it("shows the control plane's words when the status cannot be read", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(() =>
        Promise.resolve(
          jsonResponse(
            { code: "ErrInternal", message: "The Slack connection could not be read." },
            500,
          ),
        ),
      ),
    );
    renderWithProviders(<SlackConnection />);

    expect(await screen.findByText("The Slack connection could not be read.")).toBeVisible();
  });

  it("tells an admin Slack stopped responding and reconnects the same workspace", async () => {
    const user = userEvent.setup();
    stubSlack({ ...connected, broken: true });
    renderWithProviders(<SlackConnection />);

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Slack stopped responding to PDS. Reconnect Slack.");
    expect(screen.getByText("Acme Corp")).toBeInTheDocument();
    await user.click(within(alert).getByRole("button", { name: "Reconnect" }));

    await waitFor(() =>
      expect(visit).toHaveBeenCalledWith("https://slack.com/oauth/v2/authorize?state=s"),
    );
  });

  it("shows no banner while the connection works", async () => {
    stubSlack(connected);
    renderWithProviders(<SlackConnection />);

    await screen.findByText("Acme Corp");

    expect(screen.queryByRole("button", { name: "Reconnect" })).not.toBeInTheDocument();
  });
});
