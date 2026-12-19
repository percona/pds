import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithProviders } from "@/test/utils";
import { ConnectedAgents } from "./components/connected-agents";
import type { AgentSession } from "./types";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const hourAgo = new Date(Date.now() - 3_600_000).toISOString();
const later = new Date(Date.now() + 86_400_000).toISOString();

function session(overrides: Partial<AgentSession> = {}): AgentSession {
  return {
    id: "s1",
    name: "Cursor",
    host: "cursor.example",
    kind: "cimd",
    member: "Ann Lee",
    mine: true,
    team: "payments",
    access: "change",
    passwords: false,
    sqlWrites: false,
    createdAt: hourAgo,
    lastUsedAt: hourAgo,
    expiresAt: later,
    ...overrides,
  };
}

type Server = {
  sessions: AgentSession[];
  status?: number;
  deletes: string[];
  revokeStatus?: number;
};

function serve(initial: AgentSession[], extra: Partial<Server> = {}) {
  const server: Server = { sessions: initial, deletes: [], ...extra };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: string, init?: RequestInit) => {
      const json = (status: number, body: unknown) =>
        Promise.resolve(
          new Response(status === 204 ? null : JSON.stringify(body), {
            status,
            headers: { "Content-Type": "application/json" },
          }),
        );
      if (init?.method === "DELETE") {
        server.deletes.push(String(input));
        if (server.revokeStatus === 404) {
          server.sessions = [];

          return json(404, { code: "not_found", message: "That agent is not connected any more." });
        }
        server.sessions = server.sessions.filter((s) => !String(input).endsWith(`/${s.id}`));

        return json(204, null);
      }
      if (server.status) {
        return json(server.status, { code: "not_found", message: "That endpoint does not exist." });
      }

      return json(200, { sessions: server.sessions });
    }),
  );

  return server;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("ConnectedAgents", () => {
  it("lists each agent with where it runs, what it may do and when it signed in", async () => {
    serve([
      session({ passwords: true, sqlWrites: true, kind: "local", host: "", name: "PDS local" }),
      session({ id: "s2", name: "Claude", host: "claude.example", access: "read" }),
    ]);

    renderWithProviders(<ConnectedAgents />);

    const card = await screen.findByRole("region", { name: "Signed in as you" });
    expect(within(card).getByText("2")).toHaveClass("font-mono");
    const rows = within(card).getAllByRole("listitem");
    expect(rows[0]).toHaveTextContent(
      "PDS localBuilt into this control plane, Read and change, fetches database passwords, changes data with SQL, signed in 1 hour ago",
    );
    expect(
      within(rows[0] as HTMLElement).getByRole("button", { name: "Sign out PDS local" }),
    ).toBeInTheDocument();

    expect(rows[1]).toHaveTextContent("Claudeclaude.example, Read only, signed in 1 hour ago");
    expect(within(rows[1] as HTMLElement).getByText("claude.example")).toHaveClass("font-mono");
  });

  it("labels a Slack session with its workspace and Slack user, and says it is disconnected on revoke", async () => {
    serve([
      session({
        id: "s3",
        name: "Slack",
        host: "",
        kind: "slack",
        chatWorkspace: "Acme Slack",
        chatUser: "Ana",
        access: "read",
      }),
    ]);
    const user = userEvent.setup();

    renderWithProviders(<ConnectedAgents />);

    const row = await screen.findByRole("listitem");
    expect(row).toHaveTextContent(
      "SlackWorkspace Acme Slack, Slack user Ana, Read only, signed in",
    );
    expect(row).not.toHaveTextContent("No address to check");
    await user.click(within(row).getByRole("button", { name: "Sign out Slack" }));
    await vi.waitFor(() => expect(toast.success).toHaveBeenCalledWith("Slack disconnected"));
  });

  it("says when an app registered itself and has no address", async () => {
    serve([session({ kind: "dcr", host: "" })]);

    renderWithProviders(<ConnectedAgents />);

    expect(await screen.findByText("No address to check")).toBeInTheDocument();
  });

  it("shows an empty state when no agent is signed in", async () => {
    serve([]);

    renderWithProviders(<ConnectedAgents />);

    expect(
      await screen.findByText("No agent is signed in as you yet. Install a plugin above to start."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("listitem")).not.toBeInTheDocument();
  });

  it("puts other people's agents, which only an admin is sent, in their own card", async () => {
    serve([session({ mine: true }), session({ id: "s2", mine: false, member: "Bob Ray" })]);

    renderWithProviders(<ConnectedAgents />);

    const others = await screen.findByRole("region", {
      name: "Signed in by others in your organization",
    });
    expect(within(others).getByText(/Bob Ray/)).toBeInTheDocument();
    expect(
      within(others).getByRole("button", { name: "Sign out Cursor for Bob Ray" }),
    ).toBeInTheDocument();
    const mine = screen.getByRole("region", { name: "Signed in as you" });
    expect(within(mine).getByRole("button", { name: "Sign out Cursor" })).toBeInTheDocument();
  });

  it("leaves the second card out when every agent is the person's own", async () => {
    serve([session()]);

    renderWithProviders(<ConnectedAgents />);

    await screen.findByRole("region", { name: "Signed in as you" });
    expect(
      screen.queryByRole("region", { name: "Signed in by others in your organization" }),
    ).not.toBeInTheDocument();
  });

  it("signs an agent out at once and removes the row", async () => {
    const user = userEvent.setup();
    const server = serve([session()]);
    renderWithProviders(<ConnectedAgents />);

    await user.click(await screen.findByRole("button", { name: "Sign out Cursor" }));

    expect(
      await screen.findByText("No agent is signed in as you yet. Install a plugin above to start."),
    ).toBeInTheDocument();
    expect(server.deletes).toEqual(["/api/agent-sessions/s1"]);
    expect(toast.success).toHaveBeenCalledWith("Agent signed out");
  });

  it("treats an agent that is already gone as signed out", async () => {
    const user = userEvent.setup();
    serve([session()], { revokeStatus: 404 });
    renderWithProviders(<ConnectedAgents />);

    await user.click(await screen.findByRole("button", { name: "Sign out Cursor" }));

    expect(
      await screen.findByText("No agent is signed in as you yet. Install a plugin above to start."),
    ).toBeInTheDocument();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("renders nothing when the control plane does not serve agents", async () => {
    serve([], { status: 404 });

    const { container } = renderWithProviders(<ConnectedAgents />);

    await vi.waitFor(() => expect(container).toBeEmptyDOMElement());
  });
});
