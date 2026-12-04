import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ConnectionsPanel, connectionsKey } from "@/features/connections";
import { renderWithProviders } from "@/test/utils";

function jsonResponse(body: unknown, status = 200) {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: status === 204 ? undefined : { "Content-Type": "application/json" },
  });
}

const nothing = {
  servicenow: { configured: false },
  assistant: { configured: false },
  cursor: { configured: false },
};

function stubConnections(
  status: Record<string, { configured: boolean }> = nothing,
  role = "admin",
) {
  const fetchMock = vi.fn((input: string, init?: RequestInit) => {
    const path = String(input);
    const method = init?.method ?? "GET";

    if (path === "/api/auth/session") {
      return Promise.resolve(
        jsonResponse({ username: "ada", user: "Ada", organization: "Acme", team: "default", role }),
      );
    }
    if (path === "/api/connections" && method === "GET") {
      return Promise.resolve(jsonResponse(status));
    }
    const kind = path.replace("/api/connections/", "");
    if (method === "PUT") {
      status = { ...status, [kind]: { configured: true } };
      return Promise.resolve(jsonResponse(undefined, 204));
    }
    if (method === "DELETE") {
      status = { ...status, [kind]: { configured: false } };
      return Promise.resolve(jsonResponse(undefined, 204));
    }
    if (path === "/api/support/tickets") {
      return Promise.resolve(jsonResponse({ tickets: [] }));
    }

    return Promise.resolve(jsonResponse({ code: "ErrNotFound", message: "missing" }, 404));
  });
  vi.stubGlobal("fetch", fetchMock);

  return fetchMock;
}

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.mocked(toast.success).mockClear();
  vi.mocked(toast.error).mockClear();
});

describe("ConnectionsPanel", () => {
  it("shows a card per connector with what it does and whether it is connected", async () => {
    stubConnections({ ...nothing, cursor: { configured: true } });

    renderWithProviders(<ConnectionsPanel />);

    const anthropic = await screen.findByRole("region", { name: "Anthropic" });
    expect(within(anthropic).getByText("Not connected")).toBeInTheDocument();
    expect(
      await within(anthropic).findByText("Chat calls Claude models for everyone in Acme"),
    ).toBeInTheDocument();
    const cursor = screen.getByRole("region", { name: "Cursor" });
    expect(within(cursor).getByText("Connected")).toBeInTheDocument();
    const serviceNow = screen.getByRole("region", { name: "ServiceNow" });
    expect(
      within(serviceNow).getByText("Support opens tickets with Percona in ServiceNow"),
    ).toBeInTheDocument();
    expect(screen.getByText(/connected\./)).toHaveTextContent(
      "1 of 3 connected. Only admins see the Connect and Disconnect buttons.",
    );
    expect(screen.getByRole("link", { name: "AI agents" })).toHaveAttribute("href", "/agents");
  });

  it("offers an admin Connect, and Replace and Disconnect once connected", async () => {
    stubConnections({ ...nothing, cursor: { configured: true } });

    renderWithProviders(<ConnectionsPanel />);

    const anthropic = await screen.findByRole("region", { name: "Anthropic" });
    expect(await within(anthropic).findByRole("button", { name: "Connect" })).toBeInTheDocument();
    expect(within(anthropic).queryByRole("button", { name: "Disconnect" })).toBeNull();
    const cursor = screen.getByRole("region", { name: "Cursor" });
    expect(within(cursor).getByRole("button", { name: "Replace" })).toBeInTheDocument();
    expect(within(cursor).getByRole("button", { name: "Disconnect" })).toBeInTheDocument();
  });

  it("offers a member who is not an admin no way to change a key", async () => {
    stubConnections({ ...nothing, cursor: { configured: true } }, "user");

    renderWithProviders(<ConnectionsPanel />);

    const cursor = await screen.findByRole("region", { name: "Cursor" });
    expect(within(cursor).getByText("Connected")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryAllByRole("button")).toHaveLength(0));
  });

  it("connects ServiceNow from its dialog and sends only the client token", async () => {
    const fetchMock = stubConnections();
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await screen.findByRole("region", { name: "ServiceNow" });
    await user.click(await within(card).findByRole("button", { name: "Connect" }));
    const dialog = await screen.findByRole("dialog", { name: "Connect ServiceNow" });
    expect(dialog).toHaveTextContent(
      "Support opens tickets with Percona in ServiceNow. PDS stores it for the organization, and it never comes back on screen.",
    );
    const save = within(dialog).getByRole("button", { name: "Save" });
    expect(save).toBeDisabled();
    await user.type(within(dialog).getByLabelText("Client token"), "client-token");
    await user.click(save);

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(toast.success).toHaveBeenCalledWith("ServiceNow connected");
    expect(await within(card).findByText("Connected")).toBeInTheDocument();
    const put = fetchMock.mock.calls.find(
      ([path, init]) => String(path) === "/api/connections/servicenow" && init?.method === "PUT",
    );
    expect(put?.[1]?.body).toBe(JSON.stringify({ clientToken: "client-token" }));
  });

  it("connects Anthropic with an optional base URL left out", async () => {
    const fetchMock = stubConnections();
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await screen.findByRole("region", { name: "Anthropic" });
    await user.click(await within(card).findByRole("button", { name: "Connect" }));
    const dialog = await screen.findByRole("dialog", { name: "Connect Anthropic" });
    expect(within(dialog).getByLabelText("Base URL (optional)")).toBeInTheDocument();
    await user.type(within(dialog).getByLabelText("API key"), "sk-ant-test");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    const put = fetchMock.mock.calls.find(
      ([path, init]) => String(path) === "/api/connections/assistant" && init?.method === "PUT",
    );
    expect(put?.[1]?.body).toBe(JSON.stringify({ apiKey: "sk-ant-test" }));
  });

  it("keeps the dialog open with the control plane's sentence when a save fails", async () => {
    const fetchMock = stubConnections();
    const user = userEvent.setup();
    const answer = fetchMock.getMockImplementation()!;
    fetchMock.mockImplementation((input: string, init?: RequestInit) =>
      String(input) === "/api/connections/cursor"
        ? Promise.resolve(
            jsonResponse({ code: "ErrDownstream", message: "The key could not be stored." }, 502),
          )
        : answer(input, init),
    );

    renderWithProviders(<ConnectionsPanel />);

    const card = await screen.findByRole("region", { name: "Cursor" });
    await user.click(await within(card).findByRole("button", { name: "Connect" }));
    const dialog = await screen.findByRole("dialog", { name: "Connect Cursor" });
    await user.type(within(dialog).getByLabelText("API key"), "sk-cursor-secret");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "The key could not be stored.",
    );
    expect(JSON.stringify(fetchMock.mock.results)).not.toContain("sk-cursor-secret");
  });

  it("disconnects after confirming and says what stops", async () => {
    stubConnections({ ...nothing, assistant: { configured: true } });
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await screen.findByRole("region", { name: "Anthropic" });
    await user.click(await within(card).findByRole("button", { name: "Disconnect" }));
    const dialog = await screen.findByRole("dialog", { name: "Disconnect Anthropic" });
    expect(dialog).toHaveTextContent(
      "PDS forgets the Anthropic key for everyone in Acme. Chat stops using it until an admin connects it again.",
    );
    await user.click(within(dialog).getByRole("button", { name: "Disconnect" }));

    expect(await within(card).findByText("Not connected")).toBeInTheDocument();
    expect(toast.success).toHaveBeenCalledWith("Anthropic disconnected");
  });

  it("replaces the cards with the error when a later read fails", async () => {
    let fail = false;
    const answer = stubConnections().getMockImplementation()!;
    vi.stubGlobal(
      "fetch",
      vi.fn((input: string, init?: RequestInit) =>
        fail && String(input) === "/api/connections"
          ? Promise.resolve(
              jsonResponse(
                { code: "ErrDownstream", message: "Connections could not be read." },
                502,
              ),
            )
          : answer(input, init),
      ),
    );

    const { queryClient } = renderWithProviders(<ConnectionsPanel />);
    expect(await screen.findByRole("region", { name: "ServiceNow" })).toBeInTheDocument();

    fail = true;
    await queryClient.invalidateQueries({ queryKey: connectionsKey });

    expect(await screen.findByTestId("connections-error")).toHaveTextContent(
      "Connections could not be read.",
    );
    expect(screen.queryByRole("region", { name: "ServiceNow" })).not.toBeInTheDocument();
  });
});

describe("ConnectionsPanel with the assistant off", () => {
  it("hides every model key, and keeps ServiceNow", async () => {
    stubConnections();

    renderWithProviders(<ConnectionsPanel />, { flags: { assistant: false } });

    expect(await screen.findByRole("region", { name: "ServiceNow" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Anthropic" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Cursor" })).not.toBeInTheDocument();
    expect(screen.getByText(/connected\./)).toHaveTextContent("0 of 1 connected.");
  });
});

describe("ConnectionsPanel with a stored key for a removed provider", () => {
  it("offers only the Anthropic, Cursor and ServiceNow cards", async () => {
    // A control plane that has not restarted yet may still report the old keys.
    stubConnections({
      ...nothing,
      openai: { configured: true },
      gemini: { configured: true },
    });

    renderWithProviders(<ConnectionsPanel />);

    expect(await screen.findByRole("region", { name: "Anthropic" })).toBeInTheDocument();
    expect(screen.getAllByRole("region")).toHaveLength(3);
    expect(screen.getByText(/connected\./)).toHaveTextContent("0 of 3 connected.");
  });
});
