import type { QueryClient } from "@tanstack/react-query";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ConnectionsPanel } from "@/features/connections";
import type { SixtaStatus } from "@/features/connections";
import { renderWithProviders } from "@/test/utils";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const keys = {
  servicenow: { configured: false },
  assistant: { configured: false },
  cursor: { configured: false },
};

const hosted: SixtaStatus = { mode: "partner", state: "not_connected" };
const selfHosted: SixtaStatus = { mode: "paste", state: "not_connected" };

const enabled: SixtaStatus = {
  mode: "partner",
  state: "enabled",
  source: "partner",
  enabledBy: "Ada",
  enabledAt: "2026-12-09T10:00:00Z",
  allowance: {
    used: 12,
    limit: 30,
    resetsAt: "2027-01-01T00:00:00Z",
    synthesis: true,
    talkToSixtaUrl: "https://sixta.example/talk",
  },
};

/** A control plane that moves Sixta the way the routes do, and records what it was sent. */
function stubSixta(initial: SixtaStatus | undefined, role = "admin") {
  let sixta = initial;
  const fail: { path?: string; status: number; message: string } = { status: 0, message: "" };
  const sent: { path: string; method: string; body?: string }[] = [];
  const fetchMock = vi.fn((input: string, init?: RequestInit) => {
    const path = String(input);
    const method = init?.method ?? "GET";

    if (path === "/api/auth/session") {
      return Promise.resolve(
        jsonResponse({ username: "ada", user: "Ada", organization: "Acme", team: "default", role }),
      );
    }
    if (path === "/api/connections" && method === "GET") {
      return Promise.resolve(jsonResponse({ ...keys, ...(sixta ? { sixta } : {}) }));
    }
    if (path.startsWith("/api/connections/sixta")) {
      const body = init?.body as string | undefined;
      sent.push(body === undefined ? { path, method } : { path, method, body });
      if (fail.path === path) {
        return Promise.resolve(
          jsonResponse({ code: "ErrDownstream", message: fail.message }, fail.status),
        );
      }
      sixta = sixtaAfter(path, method, sixta);

      return Promise.resolve(jsonResponse(sixta));
    }
    if (path === "/api/support/tickets") {
      return Promise.resolve(jsonResponse({ tickets: [] }));
    }

    return Promise.resolve(jsonResponse({ code: "ErrNotFound", message: "missing" }, 404));
  });
  vi.stubGlobal("fetch", fetchMock);

  return { sent, fail };
}

function sixtaAfter(path: string, method: string, current: SixtaStatus | undefined): SixtaStatus {
  const base = current ?? hosted;
  if (method === "DELETE") {
    return { mode: base.mode, state: "not_connected" };
  }
  if (path.endsWith("/token")) {
    return { mode: "paste", state: "enabled", source: "pasted", enabledBy: "Ada" };
  }
  const state = {
    enable: "enabled",
    pause: "paused",
    resume: "enabled",
    disable: "disabled",
  }[path.split("/").pop() ?? ""] as SixtaStatus["state"];

  return { ...enabled, ...base, state, source: "partner", enabledBy: "Ada" };
}

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

afterEach(() => {
  vi.unstubAllGlobals();
  vi.mocked(toast.success).mockClear();
});

/** Everything the mutation cache keeps in memory, as text, variables included. */
function heldByMutations(queryClient: QueryClient): string {
  return JSON.stringify(
    queryClient
      .getMutationCache()
      .getAll()
      .map((mutation) => mutation.state),
  );
}

async function sixtaCard() {
  return screen.findByRole("region", { name: "Sixta" });
}

describe("the Sixta card is behind the flag", () => {
  it("is absent when the control plane sends no Sixta state", async () => {
    stubSixta(undefined);

    renderWithProviders(<ConnectionsPanel />);

    expect(await screen.findByRole("region", { name: "ServiceNow" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Sixta" })).not.toBeInTheDocument();
  });

  it("is absent with the sixta flag off, even if a state arrives", async () => {
    stubSixta(hosted);

    renderWithProviders(<ConnectionsPanel />, { flags: { sixta: false } });

    expect(await screen.findByRole("region", { name: "ServiceNow" })).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Sixta" })).not.toBeInTheDocument();
  });
});

describe("the Sixta card on a Percona-hosted control plane", () => {
  it("shows Not connected, the technical preview label and the data statement", async () => {
    stubSixta(hosted);

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(within(card).getByText("Technical preview")).toBeInTheDocument();
    expect(within(card).getByText("Not connected")).toBeInTheDocument();
    expect(card).toHaveTextContent(
      "Sixta receives named settings, table statistics, normalised query shapes, table and index definitions and metrics of your PostgreSQL and MySQL databases, as a processor for Acme. No row data, statement values or credentials leave your environment.",
    );
    expect(within(card).getByRole("button", { name: "Enable" })).toBeInTheDocument();
    expect(within(card).queryByLabelText("Sixta token")).not.toBeInTheDocument();
  });

  it("shows the data statement before the admin confirms, and enables on confirm", async () => {
    const { sent } = stubSixta(hosted);
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    await user.click(within(card).getByRole("button", { name: "Enable" }));
    const dialog = await screen.findByRole("dialog", { name: "Enable Sixta" });
    expect(dialog).toHaveTextContent("No row data, statement values or credentials leave");
    expect(sent).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Enable" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(sent).toEqual([{ path: "/api/connections/sixta/enable", method: "POST" }]);
    expect(toast.success).toHaveBeenCalledWith("Sixta enabled");
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(within(card).getByRole("button", { name: "Pause" })).toBeInTheDocument();
    expect(within(card).getByRole("button", { name: "Disable" })).toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Enable" })).not.toBeInTheDocument();
    // The statement stays on the card.
    expect(card).toHaveTextContent("No row data, statement values or credentials leave");
  });

  it("keeps the dialog open with the control plane's sentence when Enable fails", async () => {
    const { fail } = stubSixta(hosted);
    fail.path = "/api/connections/sixta/enable";
    fail.status = 502;
    fail.message = "Sixta could not be reached. Try again in a moment.";
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    await user.click(within(card).getByRole("button", { name: "Enable" }));
    const dialog = await screen.findByRole("dialog", { name: "Enable Sixta" });
    await user.click(within(dialog).getByRole("button", { name: "Enable" }));

    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "Sixta could not be reached. Try again in a moment.",
    );
    expect(within(card).getByText("Not connected")).toBeInTheDocument();
  });

  it("shows the meter, and pauses and resumes", async () => {
    const { sent } = stubSixta(enabled);
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(card).toHaveTextContent("Sixta reads: 12 of 30 this month");
    expect(card).toHaveTextContent("Enabled by Ada");
    expect(within(card).queryByText(/Full reads resume/)).not.toBeInTheDocument();

    await user.click(within(card).getByRole("button", { name: "Pause" }));
    expect(await within(card).findByText("Paused")).toBeInTheDocument();
    expect(toast.success).toHaveBeenCalledWith("Sixta paused");
    expect(within(card).queryByRole("button", { name: "Pause" })).not.toBeInTheDocument();

    await user.click(within(card).getByRole("button", { name: "Resume" }));
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(toast.success).toHaveBeenCalledWith("Sixta resumed");
    expect(sent.map((call) => call.path)).toEqual([
      "/api/connections/sixta/pause",
      "/api/connections/sixta/resume",
    ]);
  });

  it("shows the control plane's sentence under the buttons when Pause fails", async () => {
    const { fail } = stubSixta(enabled);
    fail.path = "/api/connections/sixta/pause";
    fail.status = 409;
    fail.message = "Sixta is not in a state where that is possible. Refresh and try again.";
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    await user.click(await within(card).findByRole("button", { name: "Pause" }));

    expect(await within(card).findByRole("alert")).toHaveTextContent(
      "Sixta is not in a state where that is possible. Refresh and try again.",
    );
    expect(within(card).getByText("Enabled")).toBeInTheDocument();
  });

  it("says stored findings are deleted before it disables", async () => {
    const { sent } = stubSixta({ ...enabled, state: "paused" });
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText("Paused")).toBeInTheDocument();
    await user.click(within(card).getByRole("button", { name: "Disable" }));
    const dialog = await screen.findByRole("dialog", { name: "Disable Sixta" });
    expect(dialog).toHaveTextContent("The Sixta findings stored in PDS are deleted.");
    expect(sent).toHaveLength(0);
    await user.click(within(dialog).getByRole("button", { name: "Disable" }));

    expect(await within(card).findByText("Disabled")).toBeInTheDocument();
    expect(toast.success).toHaveBeenCalledWith("Sixta disabled");
    expect(sent).toEqual([{ path: "/api/connections/sixta/disable", method: "POST" }]);
    expect(within(card).getByRole("button", { name: "Enable" })).toBeInTheDocument();
    expect(card).not.toHaveTextContent("Sixta reads:");
  });

  it("says when full reads resume, with Sixta's own link, once the allowance is spent", async () => {
    stubSixta({
      ...enabled,
      allowance: { ...enabled.allowance!, used: 30, synthesis: false },
    });

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(card).toHaveTextContent("Sixta reads: 30 of 30 this month");
    const resumes = new Date("2027-01-01T00:00:00Z").toLocaleDateString(undefined, {
      year: "numeric",
      month: "short",
      day: "numeric",
    });
    expect(card).toHaveTextContent(`Full reads resume on ${resumes}.`);
    expect(within(card).getByRole("link", { name: /Talk to Sixta/ })).toHaveAttribute(
      "href",
      "https://sixta.example/talk",
    );
  });

  it("offers no link when the allowance carries a link that is not https", async () => {
    stubSixta({
      ...enabled,
      allowance: {
        used: 30,
        limit: 30,
        synthesis: false,
        talkToSixtaUrl: "javascript:alert(1)",
      },
    });

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText(/Full reads resume/)).toHaveTextContent(
      "Full reads resume when the allowance resets.",
    );
    expect(within(card).queryByRole("link")).not.toBeInTheDocument();
  });

  it("shows no meter until Sixta has reported an allowance", async () => {
    stubSixta({ ...enabled, allowance: undefined });

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(card).not.toHaveTextContent("Sixta reads:");
  });

  it("never shows a price", async () => {
    stubSixta(enabled);

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(card.textContent).not.toMatch(/[$€£]|\bprice|\bpricing|\bper month\b/i);
  });

  it("shows a member the state and the meter, and no control", async () => {
    stubSixta(enabled, "user");

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(card).toHaveTextContent("Sixta reads: 12 of 30 this month");
    expect(within(card).queryByRole("button")).not.toBeInTheDocument();
  });
});

describe("the Sixta card on a self-hosted control plane", () => {
  it("shows Not connected, a token field and a link to Sixta, with no Enable or Pause", async () => {
    stubSixta(selfHosted);

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(within(card).getByText("Not connected")).toBeInTheDocument();
    const field = within(card).getByLabelText("Sixta token");
    expect(field).toHaveAttribute("type", "password");
    expect(field).toHaveAttribute("autocomplete", "off");
    expect(within(card).getByRole("link", { name: /Get a token from Sixta/ })).toHaveAttribute(
      "href",
      "https://sixta.ai",
    );
    expect(within(card).queryByRole("button", { name: "Enable" })).not.toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Pause" })).not.toBeInTheDocument();
    expect(within(card).getByRole("button", { name: "Connect" })).toBeDisabled();
  });

  it("sends the token once, clears the field and shows Disconnect", async () => {
    const { sent } = stubSixta(selfHosted);
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    await user.type(within(card).getByLabelText("Sixta token"), "  sx-secret-token  ");
    await user.click(within(card).getByRole("button", { name: "Connect" }));

    expect(await within(card).findByText("Enabled")).toBeInTheDocument();
    expect(sent).toEqual([
      {
        path: "/api/connections/sixta/token",
        method: "PUT",
        body: JSON.stringify({ token: "sx-secret-token" }),
      },
    ]);
    expect(toast.success).toHaveBeenCalledWith("Sixta connected");
    expect(card.textContent).not.toContain("sx-secret-token");
    expect(within(card).queryByLabelText("Sixta token")).not.toBeInTheDocument();
    expect(within(card).getByRole("button", { name: "Disconnect" })).toBeInTheDocument();
    expect(within(card).queryByRole("button", { name: "Pause" })).not.toBeInTheDocument();
  });

  it("clears the field and shows the sentence when the token is refused", async () => {
    const { fail } = stubSixta(selfHosted);
    fail.path = "/api/connections/sixta/token";
    fail.status = 400;
    fail.message = "Paste the token from Sixta. It has no spaces.";
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    await user.type(within(card).getByLabelText("Sixta token"), "bad-token");
    await user.click(within(card).getByRole("button", { name: "Connect" }));

    expect(await within(card).findByRole("alert")).toHaveTextContent(
      "Paste the token from Sixta. It has no spaces.",
    );
    expect(within(card).getByLabelText("Sixta token")).toHaveValue("");
    expect(card.textContent).not.toContain("bad-token");
  });

  it("leaves no pasted token in the mutation cache after a save", async () => {
    stubSixta(selfHosted);
    const user = userEvent.setup();

    const { queryClient } = renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    await user.type(within(card).getByLabelText("Sixta token"), "sx-secret-token");
    await user.click(within(card).getByRole("button", { name: "Connect" }));
    expect(await within(card).findByText("Enabled")).toBeInTheDocument();

    await waitFor(() => expect(heldByMutations(queryClient)).not.toContain("sx-secret-token"));
  });

  it("leaves no pasted token in the mutation cache after a refused save", async () => {
    const { fail } = stubSixta(selfHosted);
    fail.path = "/api/connections/sixta/token";
    fail.status = 400;
    fail.message = "Paste the token from Sixta. It has no spaces.";
    const user = userEvent.setup();

    const { queryClient } = renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    await user.type(within(card).getByLabelText("Sixta token"), "bad-token");
    await user.click(within(card).getByRole("button", { name: "Connect" }));
    expect(await within(card).findByRole("alert")).toHaveTextContent(
      "Paste the token from Sixta. It has no spaces.",
    );

    await waitFor(() => expect(heldByMutations(queryClient)).not.toContain("bad-token"));
  });

  it("disconnects after confirming and says the token stays valid at Sixta", async () => {
    const { sent } = stubSixta({
      mode: "paste",
      state: "enabled",
      source: "pasted",
      enabledBy: "Ada",
      enabledAt: "2026-12-09T10:00:00Z",
    });
    const user = userEvent.setup();

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(card).toHaveTextContent("Token pasted by Ada");
    await user.click(await within(card).findByRole("button", { name: "Disconnect" }));
    const dialog = await screen.findByRole("dialog", { name: "Disconnect Sixta" });
    expect(dialog).toHaveTextContent("The Sixta findings stored in PDS are deleted.");
    expect(dialog).toHaveTextContent("The token stays valid at Sixta until you revoke it there.");
    await user.click(within(dialog).getByRole("button", { name: "Disconnect" }));

    expect(await within(card).findByText("Not connected")).toBeInTheDocument();
    expect(toast.success).toHaveBeenCalledWith("Sixta disconnected");
    expect(sent).toEqual([{ path: "/api/connections/sixta", method: "DELETE" }]);
  });

  it("offers a new token and Disconnect when Sixta turned the connection off", async () => {
    stubSixta({ mode: "paste", state: "disabled", source: "pasted", enabledBy: "Ada" });

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(await within(card).findByText("Disabled")).toBeInTheDocument();
    expect(within(card).getByLabelText("Sixta token")).toBeInTheDocument();
    expect(within(card).getByRole("button", { name: "Disconnect" })).toBeInTheDocument();
  });

  it("shows a member no field", async () => {
    stubSixta(selfHosted, "user");

    renderWithProviders(<ConnectionsPanel />);

    const card = await sixtaCard();
    expect(within(card).getByText("Not connected")).toBeInTheDocument();
    expect(within(card).queryByLabelText("Sixta token")).not.toBeInTheDocument();
    expect(within(card).queryByRole("button")).not.toBeInTheDocument();
  });
});
