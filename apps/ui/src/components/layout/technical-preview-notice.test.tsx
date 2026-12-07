import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { TechnicalPreviewNotice } from "@/components/layout/technical-preview-notice";
import { renderWithProviders } from "@/test/utils";

const disclaimer = [
  "Percona Database Service is a technical preview.",
  "PDS is not covered by Percona support commitments,",
  "For now, it's not recommended for production, use with caution.",
];

describe("TechnicalPreviewNotice", () => {
  it("shows a Technical Preview label that opens the disclaimer, with no popup until then", () => {
    renderWithProviders(<TechnicalPreviewNotice />);

    expect(
      screen.getByRole("button", { name: "Technical Preview, open the disclaimer" }),
    ).toBeVisible();
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("opens the popup on click and says the disclaimer word for word, one line each", async () => {
    const user = userEvent.setup();
    renderWithProviders(<TechnicalPreviewNotice />);

    await user.click(screen.getByRole("button", { name: /Technical Preview/ }));

    const popup = await screen.findByRole("dialog");
    const lines = within(popup)
      .getAllByText(/./, { selector: "p" })
      .map((line) => line.textContent);
    expect(lines).toEqual(disclaimer);
  });

  it.each([["{Enter}"], [" "]])("opens the popup from the keyboard with %j", async (key) => {
    const user = userEvent.setup();
    renderWithProviders(<TechnicalPreviewNotice />);

    await user.tab();
    expect(screen.getByRole("button", { name: /Technical Preview/ })).toHaveFocus();
    await user.keyboard(key);

    expect(await screen.findByRole("dialog")).toBeVisible();
  });

  it("closes on Escape and returns focus to the label", async () => {
    const user = userEvent.setup();
    renderWithProviders(<TechnicalPreviewNotice />);
    const label = screen.getByRole("button", { name: /Technical Preview/ });

    await user.click(label);
    await screen.findByRole("dialog");
    await user.keyboard("{Escape}");

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(label).toHaveFocus();
  });

  it("closes with the Close button", async () => {
    const user = userEvent.setup();
    renderWithProviders(<TechnicalPreviewNotice />);
    const label = screen.getByRole("button", { name: /Technical Preview/ });

    await user.click(label);
    await user.click(await screen.findByRole("button", { name: "Close" }));

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(label).toHaveFocus();
  });
});
