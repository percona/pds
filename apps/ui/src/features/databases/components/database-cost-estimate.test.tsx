import { screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { awsPricesGeneratedOn } from "@/lib/aws-prices";
import { renderWithProviders } from "@/test/utils";
import { DatabaseCostEstimate } from "./database-cost-estimate";

const staging = { members: 3, storageGb: 100 };

function rows() {
  return within(screen.getByRole("list")).getAllByRole("listitem");
}

describe("DatabaseCostEstimate", () => {
  it("shows what a Staging database adds in us-west-2 and where the prices come from", () => {
    renderWithProviders(
      <DatabaseCostEstimate {...staging} engine="mysql" access="private" region="us-west-2" />,
    );

    expect(
      screen.getByRole("heading", { name: "What this database adds each month" }),
    ).toBeInTheDocument();
    expect(screen.getByText("us-west-2")).toHaveClass("font-mono");
    expect(
      screen.getByText(new RegExp(`on-demand AWS prices checked ${awsPricesGeneratedOn}`)),
    ).toBeInTheDocument();
    expect(rows().map((row) => row.textContent)).toEqual([
      "Member disks3 × 100 GB at $0.08 per GB a month$24.00",
      "Load balancer1 × $0.025 an hour$18.25",
      "Backups in S3$0.023 per GB a month, and they grow with your dataNot in the total",
    ]);
    expect(screen.getByText("About $42.25 a month")).toBeInTheDocument();
    expect(screen.getByText("Before backups and traffic.")).toBeInTheDocument();
  });

  it("adds a row and the cost of public addresses for public access", () => {
    renderWithProviders(
      <DatabaseCostEstimate {...staging} engine="mysql" access="public" region="us-west-2" />,
    );

    expect(rows().map((row) => row.textContent)).toContain(
      "Public IPv4 addresses2 × $0.005 an hour, one for each zone$7.30",
    );
    expect(screen.getByText("About $49.55 a month")).toBeInTheDocument();
  });

  it("follows the size it is given", () => {
    const { rerender } = renderWithProviders(
      <DatabaseCostEstimate
        members={1}
        storageGb={20}
        engine="mysql"
        access="private"
        region="us-west-2"
      />,
    );
    expect(screen.getByText("About $19.85 a month")).toBeInTheDocument();

    rerender(
      <DatabaseCostEstimate
        members={3}
        storageGb={250}
        engine="mysql"
        access="private"
        region="us-west-2"
      />,
    );
    expect(screen.getByText("About $78.25 a month")).toBeInTheDocument();
  });

  it("shows quantities without prices for an environment with no known region, and says why", () => {
    renderWithProviders(
      <DatabaseCostEstimate {...staging} engine="mysql" access="private" region={undefined} />,
    );

    expect(
      screen.getByText(
        "PDS does not know which AWS region this environment runs in, so the rows show quantities without prices.",
      ),
    ).toBeInTheDocument();
    expect(rows().map((row) => row.textContent)).toEqual([
      "Member disks3 × 100 GBNot priced",
      "Load balancer1 load balancerNot priced",
      "Backups in S3They grow with your dataNot priced",
    ]);
    expect(screen.queryByText(/About \$/)).not.toBeInTheDocument();
    expect(screen.queryByText(/on-demand AWS prices/)).not.toBeInTheDocument();
  });

  it("names a region it has no price list for", () => {
    renderWithProviders(
      <DatabaseCostEstimate {...staging} engine="mysql" access="public" region="ap-south-1" />,
    );

    expect(
      screen.getByText(
        "PDS has no AWS price list for ap-south-1, so the rows show quantities without prices.",
      ),
    ).toBeInTheDocument();
    expect(rows().map((row) => row.textContent)).toContain(
      "Public IPv4 addresses2 addresses, one for each zoneNot priced",
    );
  });
});
