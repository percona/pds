import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { toast } from "sonner";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TeamChannels } from "@/features/slack/components/team-channels";
import { renderWithProviders } from "@/test/utils";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

function jsonResponse(body: unknown, status = 200) {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: status === 204 ? undefined : { "Content-Type": "application/json" },
  });
}

const events = [
  "alert_critical",
  "alert_warning",
  "backup_failed",
  "restore_failed",
  "stopped_reporting",
];
const defaults = ["alert_critical", "backup_failed", "restore_failed", "stopped_reporting"];
const channels = [
  { id: "C0ALERTS", name: "alerts" },
  { id: "G0OPS", name: "ops", private: true },
];

type Team = Record<string, unknown>;

function stubMappings(initial: Team[], putStatus = 204) {
  let teams = initial;
  const fetchMock = vi.fn((input: string, init?: RequestInit) => {
    const path = String(input);
    const method = init?.method ?? "GET";

    if (path === "/api/slack/mappings" && method === "GET") {
      return Promise.resolve(jsonResponse({ events, defaultEvents: defaults, teams }));
    }
    if (path === "/api/slack/channels") {
      return Promise.resolve(jsonResponse(channels));
    }
    if (path.startsWith("/api/slack/mappings/") && method === "PUT") {
      if (putStatus === 409) {
        const body = JSON.parse(String(init?.body)) as { confirmShared: boolean };
        if (!body.confirmShared) {
          return Promise.resolve(
            jsonResponse(
              {
                code: "ErrConflict",
                message: "Members of this channel will see both teams' alerts.",
              },
              409,
            ),
          );
        }
      }
      return Promise.resolve(jsonResponse(undefined, 204));
    }
    if (path.startsWith("/api/slack/mappings/") && method === "DELETE") {
      teams = teams.map((team) => ({ teamId: team.teamId, teamName: team.teamName }));
      return Promise.resolve(jsonResponse(undefined, 204));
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

const unmapped = [
  { teamId: 1, teamName: "payments" },
  { teamId: 2, teamName: "search" },
];

function lastPut(fetchMock: ReturnType<typeof stubMappings>) {
  const call = fetchMock.mock.calls.filter(([, init]) => init?.method === "PUT").at(-1);
  return { path: String(call?.[0]), body: JSON.parse(String(call?.[1]?.body)) };
}

describe("TeamChannels", () => {
  it("lists every team with its channel or none", async () => {
    stubMappings([
      {
        teamId: 1,
        teamName: "payments",
        channelId: "G0OPS",
        channelName: "ops",
        private: true,
        events: ["alert_critical", "backup_failed"],
      },
      { teamId: 2, teamName: "search" },
    ]);
    renderWithProviders(<TeamChannels />);

    const payments = (await screen.findByText("payments")).closest("li") as HTMLElement;
    expect(within(payments).getByText("ops")).toBeVisible();
    expect(within(payments).getByText(/Critical alerts, Failed backups/)).toBeVisible();
    const search = screen.getByText("search").closest("li") as HTMLElement;
    expect(within(search).getByText("No channel")).toBeVisible();
  });

  it("says how to invite the app and lists only the channels it is in", async () => {
    const user = userEvent.setup();
    stubMappings(unmapped);
    renderWithProviders(<TeamChannels />);

    const row = (await screen.findByText("payments")).closest("li") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: "Map channel" }));

    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText(/\/invite @PDS/)).toBeVisible();
    expect(await within(dialog).findByRole("option", { name: "# alerts" })).toBeVisible();
    expect(within(dialog).getByRole("option", { name: "# ops (private)" })).toBeVisible();
  });

  it("starts a new mapping with warnings off and saves the chosen events", async () => {
    const user = userEvent.setup();
    const fetchMock = stubMappings(unmapped);
    renderWithProviders(<TeamChannels />);

    const row = (await screen.findByText("payments")).closest("li") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: "Map channel" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByRole("option", { name: "# alerts" });

    expect(within(dialog).getByRole("checkbox", { name: "Critical alerts" })).toBeChecked();
    expect(within(dialog).getByRole("checkbox", { name: "Failed backups" })).toBeChecked();
    expect(within(dialog).getByRole("checkbox", { name: "Failed restores" })).toBeChecked();
    expect(within(dialog).getByRole("checkbox", { name: "Stopped reporting" })).toBeChecked();
    expect(within(dialog).getByRole("checkbox", { name: "Warnings" })).not.toBeChecked();

    await user.selectOptions(within(dialog).getByLabelText("Channel"), "G0OPS");
    await user.click(within(dialog).getByRole("checkbox", { name: "Failed restores" }));
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Channel saved"));
    expect(lastPut(fetchMock)).toEqual({
      path: "/api/slack/mappings/1",
      body: {
        channelId: "G0OPS",
        events: ["alert_critical", "backup_failed", "stopped_reporting"],
        confirmShared: false,
      },
    });
  });

  it("asks before two teams share a channel and then confirms", async () => {
    const user = userEvent.setup();
    const fetchMock = stubMappings(unmapped, 409);
    renderWithProviders(<TeamChannels />);

    const row = (await screen.findByText("search")).closest("li") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: "Map channel" }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByRole("option", { name: "# alerts" });
    await user.selectOptions(within(dialog).getByLabelText("Channel"), "C0ALERTS");
    await user.click(within(dialog).getByRole("button", { name: "Save" }));

    expect(
      await within(dialog).findByText("Members of this channel will see both teams' alerts."),
    ).toBeVisible();
    expect(toast.success).not.toHaveBeenCalled();

    await user.click(within(dialog).getByRole("button", { name: "Share channel" }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Channel saved"));
    expect(lastPut(fetchMock).body.confirmShared).toBe(true);
  });

  it("unmaps a team", async () => {
    const user = userEvent.setup();
    const fetchMock = stubMappings([
      {
        teamId: 1,
        teamName: "payments",
        channelId: "C0ALERTS",
        channelName: "alerts",
        events: ["alert_critical"],
      },
    ]);
    renderWithProviders(<TeamChannels />);

    const row = (await screen.findByText("payments")).closest("li") as HTMLElement;
    await user.click(within(row).getByRole("button", { name: "Remove channel" }));

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/slack/mappings/1",
        expect.objectContaining({ method: "DELETE" }),
      ),
    );
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Channel removed"));
  });
});
