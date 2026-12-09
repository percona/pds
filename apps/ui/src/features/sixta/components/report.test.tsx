import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { renderWithProviders } from "@/test/utils";
import { Report } from "./report";

describe("Report", () => {
  it("renders headings, paragraphs, lists, code and bold as text", () => {
    renderWithProviders(
      <Report
        markdown={[
          "## Summary",
          "Orders is **slow** because `status` is not indexed.",
          "",
          "- First step",
          "- Second step",
          "",
          "1. One",
          "2. Two",
        ].join("\n")}
      />,
    );

    expect(screen.getByRole("heading", { name: "Summary" })).toBeInTheDocument();
    expect(screen.getByText("slow").tagName).toBe("STRONG");
    expect(screen.getByText("status").tagName).toBe("CODE");
    expect(screen.getAllByRole("list")).toHaveLength(2);
    expect(screen.getAllByRole("listitem")).toHaveLength(4);
  });

  it("never turns report text into elements", () => {
    const { container } = renderWithProviders(
      <Report markdown={'<img src=x onerror="alert(1)"> and <script>alert(2)</script>'} />,
    );

    expect(container.querySelector("img, script")).toBeNull();
    expect(screen.getByTestId("sixta-report")).toHaveTextContent("<script>alert(2)</script>");
  });

  it("links https addresses only", () => {
    renderWithProviders(
      <Report markdown="[Docs](https://docs.example/a) and [Bad](javascript:alert(1)) and [Http](http://x.example)" />,
    );

    expect(screen.getByRole("link", { name: "Docs" })).toHaveAttribute(
      "href",
      "https://docs.example/a",
    );
    expect(screen.getAllByRole("link")).toHaveLength(1);
    expect(screen.getByTestId("sixta-report")).toHaveTextContent("[Bad](javascript:alert(1))");
  });

  it("shows a code block only when it is an index statement", () => {
    renderWithProviders(
      <Report
        markdown={[
          "```sql",
          "CREATE INDEX idx_orders ON orders (customer_id);",
          "```",
          "```sql",
          "ALTER SYSTEM SET shared_buffers = '2GB';",
          "```",
        ].join("\n")}
      />,
    );

    expect(
      screen.getByText("CREATE INDEX idx_orders ON orders (customer_id);"),
    ).toBeInTheDocument();
    expect(screen.queryByText(/ALTER SYSTEM/)).not.toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Copy statement" })).toHaveLength(1);
  });
});
