import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SendFeedbackButton } from "@/features/feedback";
import { renderWithProviders } from "@/test/utils";

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

/**
 * Answers the availability read with `availability`, and each send in turn with
 * the next of `sends`, recording what was sent.
 */
function stubFeedback(availability: { available: boolean; address: string }, ...sends: Response[]) {
  const sent: unknown[] = [];
  const fetchMock = vi.fn().mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === "string" ? input : input.toString();
    if (url.startsWith("/api/feedback") && init?.method === "POST") {
      sent.push(JSON.parse(String(init.body)));

      return Promise.resolve(sends.shift() ?? new Response(null, { status: 204 }));
    }

    return Promise.resolve(jsonResponse(availability));
  });
  vi.stubGlobal("fetch", fetchMock);

  return sent;
}

const emailed = { available: true, address: "pds@percona.com" };

async function openDialog() {
  await userEvent.click(screen.getByRole("button", { name: "Send feedback" }));

  return screen.findByRole("dialog");
}

function messageField() {
  return screen.getByLabelText<HTMLTextAreaElement>("Message");
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("SendFeedbackButton", () => {
  it("sends the message with the page it was written on", async () => {
    const sent = stubFeedback(emailed);
    renderWithProviders(<SendFeedbackButton />, { route: "/databases" });

    await openDialog();
    await userEvent.type(await screen.findByLabelText("Message"), "Backups are easy to find.");
    await userEvent.click(screen.getByRole("button", { name: "Send" }));

    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(sent).toEqual([{ message: "Backups are easy to find.", page: "/databases" }]);
  });

  it("keeps Send disabled until there is a message", async () => {
    stubFeedback(emailed);
    renderWithProviders(<SendFeedbackButton />);

    await openDialog();
    await screen.findByLabelText("Message");
    expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();

    await userEvent.type(messageField(), "   ");
    expect(screen.getByRole("button", { name: "Send" })).toBeDisabled();
    expect(screen.queryByText(/expected string/i)).not.toBeInTheDocument();

    await userEvent.tab();
    expect(await screen.findByText("Write a message before you send it.")).toBeVisible();
  });

  it("says who reads it and that a reply goes to the account email", async () => {
    stubFeedback(emailed);
    renderWithProviders(<SendFeedbackButton />);

    await openDialog();

    expect(
      await screen.findByText(
        "The PDS team reads every message and replies to the email on your account, if it has one.",
      ),
    ).toBeVisible();
  });

  it("keeps the message and shows why when the send fails", async () => {
    stubFeedback(
      emailed,
      jsonResponse(
        {
          code: "ErrDownstream",
          message: "Your feedback was not sent. Try again in a moment.",
        },
        502,
      ),
    );
    renderWithProviders(<SendFeedbackButton />);

    await openDialog();
    await userEvent.type(await screen.findByLabelText("Message"), "Hello");
    await userEvent.click(screen.getByRole("button", { name: "Send" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Your feedback was not sent. Try again in a moment.",
    );
    expect(messageField()).toHaveValue("Hello");
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("offers the address to write to when the control plane cannot send", async () => {
    stubFeedback({ available: false, address: "pds@percona.com" });
    renderWithProviders(<SendFeedbackButton />);

    await openDialog();

    const link = await screen.findByRole("link", { name: "pds@percona.com" });
    expect(link).toHaveAttribute("href", "mailto:pds@percona.com");
    expect(screen.queryByLabelText("Message")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Send" })).not.toBeInTheDocument();
  });

  it("starts empty again after a message was sent", async () => {
    stubFeedback(emailed);
    renderWithProviders(<SendFeedbackButton />);

    await openDialog();
    await userEvent.type(await screen.findByLabelText("Message"), "First");
    await userEvent.click(screen.getByRole("button", { name: "Send" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());

    await openDialog();
    expect(await screen.findByLabelText("Message")).toHaveValue("");
  });
});
