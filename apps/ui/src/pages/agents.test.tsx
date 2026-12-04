import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AppRoutes } from "@/routes";
import { renderWithProviders } from "@/test/utils";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

type Stub = {
  session?: Record<string, unknown>;
  teams?: string[];
  ai?: { access: string; passwords: boolean; sqlWrites: boolean };
};

function stubSession({ session = { username: "acme" }, teams = [], ai }: Stub = {}) {
  const answers: Record<string, unknown> = {
    "/api/auth/session": session,
    "/api/auth/methods": { methods: ["oidc", "password"] },
    "/api/teams": { teams: teams.map((name) => ({ name })) },
    "/api/users": { users: [] },
    "/api/agent-sessions": { sessions: [] },
    ...(ai ? { "/api/organization/ai": ai } : {}),
  };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: string) =>
      Promise.resolve(
        new Response(JSON.stringify(answers[String(input)] ?? {}), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    ),
  );
}

beforeEach(() => stubSession());

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

async function openPage() {
  const user = userEvent.setup();
  renderWithProviders(<AppRoutes />, { route: "/agents" });
  await screen.findByRole("heading", { level: 1, name: "AI agents" });

  return user;
}

async function copied(user: ReturnType<typeof userEvent.setup>, button: string) {
  await user.click(await screen.findByRole("button", { name: button }));

  return navigator.clipboard.readText();
}

const origin = window.location.origin;

function headings(level: number) {
  return screen.getAllByRole("heading", { level }).map((h) => h.textContent);
}

/** Opens a disclosure by its summary text. */
async function disclose(user: ReturnType<typeof userEvent.setup>, summary: string) {
  await user.click(screen.getByText(summary));
}

describe("AgentsPage", () => {
  it("says the plugin's data server serves the three engines", async () => {
    await openPage();

    expect(
      await screen.findByText(
        "The pds plugin, with a local data server for MySQL, PostgreSQL, and MongoDB",
      ),
    ).toBeInTheDocument();
  });

  it("offers the plugins first, then any MCP client, then the agents signed in", async () => {
    await openPage();
    await screen.findByRole("heading", { level: 2, name: "Signed in as you" });

    expect(headings(2)).toEqual(["Plugins", "Any MCP client", "Signed in as you"]);
    const plugins = screen.getByRole("region", { name: "Plugins" });
    expect(
      within(plugins)
        .getAllByRole("heading", { level: 3 })
        .map((h) => h.textContent),
    ).toEqual(["Claude Code", "Cursor"]);
  });

  it("copies the exact Claude Code install commands and, opened, the update commands", async () => {
    const user = await openPage();

    expect(await copied(user, "Copy install commands")).toBe(
      "claude plugin marketplace add percona/pds\nclaude plugin install pds@percona-pds",
    );
    expect(toast.success).toHaveBeenLastCalledWith("Install commands copied");

    const claude = screen.getByRole("region", { name: "Claude Code" });
    expect(within(claude).getByText("Update the plugin").closest("details")).not.toHaveAttribute(
      "open",
    );
    await disclose(user, "Update the plugin");
    expect(await copied(user, "Copy update commands")).toBe(
      "claude plugin marketplace update percona-pds\nclaude plugin update pds@percona-pds",
    );
    expect(within(claude).getByText("Restart Claude Code after the update.")).toBeVisible();
  });

  it("starts Claude Code with this control plane's address when it is not the default", async () => {
    const user = await openPage();

    expect(await copied(user, "Copy start command")).toBe(`PDS_URL=${origin} claude`);
  });

  it("gives this control plane's /mcp address to add by hand in Cursor", async () => {
    const user = await openPage();

    const cursor = screen.getByRole("region", { name: "Cursor" });
    expect(within(cursor).getByText("percona-pds")).toBeInTheDocument();
    await user.click(within(cursor).getByRole("button", { name: "Copy address" }));

    expect(await navigator.clipboard.readText()).toBe(`${origin}/mcp`);
    expect(toast.success).toHaveBeenLastCalledWith("Address copied");
  });

  it("leaves out the by-hand address and the start command on pds.percona.com", async () => {
    vi.stubGlobal("location", { ...window.location, origin: "https://pds.percona.com" });
    await openPage();

    const cursor = screen.getByRole("region", { name: "Cursor" });
    expect(within(cursor).queryByRole("button", { name: "Copy address" })).not.toBeInTheDocument();
    expect(within(cursor).getAllByRole("listitem")[2]).toHaveTextContent(
      "Install pds and sign in in your browser. It already points at pds.percona.com.",
    );
    expect(screen.queryByRole("button", { name: "Copy start command" })).not.toBeInTheDocument();
    const claude = screen.getByRole("region", { name: "Claude Code" });
    expect(within(claude).getByText(/so there is no address to set/)).toBeInTheDocument();
    const others = screen.getByRole("region", { name: "Any MCP client" });
    expect(within(others).getByText("https://pds.percona.com/mcp")).toBeInTheDocument();
  });

  it("shows the address for any MCP client and copies it", async () => {
    const user = await openPage();

    const others = screen.getByRole("region", { name: "Any MCP client" });
    expect(within(others).getByText(`${origin}/mcp`)).toBeInTheDocument();
    expect(
      within(others).getByText(
        "Claude Desktop, VS Code and other clients that support remote servers",
      ),
    ).toBeInTheDocument();
    expect(
      within(others).getByText(
        "Add this address as a remote MCP server. Your client opens the browser to sign in. Check what the agent may do, then allow it.",
      ),
    ).toBeInTheDocument();
    await user.click(within(others).getByRole("button", { name: "Copy address" }));

    expect(await navigator.clipboard.readText()).toBe(`${origin}/mcp`);
  });

  it("keeps the local command behind a disclosure", async () => {
    await openPage();

    const local = screen.getByText("My client only runs a local command").closest("details");
    expect(local).not.toHaveAttribute("open");
    expect(local).toContainElement(screen.getByRole("button", { name: "Copy sign in command" }));
  });

  it("copies the bridge login and config with no password or environment sign in", async () => {
    const user = await openPage();
    await disclose(user, "My client only runs a local command");

    const login = await copied(user, "Copy sign in command");
    const config = await copied(user, "Copy config");

    expect(login).toBe(`PDS_URL=${origin} npx -y @gas-lab/pds-mcp@next login --access read`);
    expect(JSON.parse(config)).toEqual({
      mcpServers: {
        pds: { command: "npx", args: ["-y", "@gas-lab/pds-mcp@next"], env: { PDS_URL: origin } },
      },
    });
    expect(toast.success).toHaveBeenCalledWith("Sign in command copied");
    expect(toast.success).toHaveBeenLastCalledWith("Config copied");
    expect(document.body.textContent).not.toMatch(
      /PDS_USERNAME|PDS_PASSWORD|PDS_ORGANIZATION|PDS_TEAM|PDS_ALLOW|your-password/,
    );
    expect(screen.queryByLabelText(/password/i)).not.toBeInTheDocument();
  });

  it("names the access the person chose in the login command, with more than color", async () => {
    const user = await openPage();
    await disclose(user, "My client only runs a local command");

    expect(screen.getByRole("radio", { name: /Read only/ })).toBeChecked();
    const write = screen.getByRole("radio", { name: /Read and change/ });
    await user.click(write);

    expect(write).toBeChecked();
    expect(await copied(user, "Copy sign in command")).toContain(" login --access change");

    await user.click(screen.getByRole("radio", { name: /Read, change and delete/ }));
    expect(await copied(user, "Copy sign in command")).toContain(" login --access delete");
  });

  it("says the agent signs in as the person", async () => {
    await openPage();

    expect(await screen.findByText(/signs in as you/)).toBeInTheDocument();
    expect(screen.queryByText(/username and password/)).not.toBeInTheDocument();
  });
});

describe("What the organization allows", () => {
  it("says in one sentence what the organization lets agents do", async () => {
    stubSession({
      session: { username: "bob", role: "user", organization: "Acme Corp" },
      ai: { access: "change", passwords: true, sqlWrites: false },
    });
    await openPage();

    const note = await screen.findByRole("note");
    expect(note).toHaveTextContent(
      "Acme Corp lets agents read and change databases. Deleting stays with people. An admin sets this in Organization settings.",
    );
    expect(within(note).queryByRole("link")).not.toBeInTheDocument();
  });

  it("links an admin to Organization settings", async () => {
    stubSession({
      session: { username: "ada", role: "admin", organization: "Acme Corp" },
      ai: { access: "read", passwords: false, sqlWrites: false },
    });
    await openPage();

    const note = await screen.findByRole("note");
    expect(note).toHaveTextContent(
      "Acme Corp lets agents read databases. Changing and deleting stay with people.",
    );
    expect(within(note).getByRole("link", { name: "Organization settings" })).toHaveAttribute(
      "href",
      "/settings",
    );
  });
});
