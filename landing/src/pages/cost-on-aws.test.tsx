import { render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

const usEast1 = {
  nodeHour: { "t3.2xlarge": 0.3328, "m6i.xlarge": 0.192 },
  eksControlPlaneHour: 0.1,
  natGatewayHour: 0.045,
  gp3GbMonth: 0.08,
  publicIpv4Hour: 0.005,
  loadBalancerHour: 0.025,
  s3StandardGbMonth: 0.023,
};

async function renderPage(prices: unknown, generatedOn: string) {
  vi.resetModules();
  vi.doMock("../../../apps/ui/src/lib/aws-prices", () => ({
    awsPrices: { "us-east-1": prices },
    awsPricesGeneratedOn: generatedOn,
  }));
  const { CostOnAwsPage } = await import("./cost-on-aws");
  return render(<CostOnAwsPage />);
}

afterEach(() => {
  vi.doUnmock("../../../apps/ui/src/lib/aws-prices");
});

describe("Cost on AWS page", () => {
  it("shows the us-east-1 prices and totals it showed before the price file", async () => {
    await renderPage(usEast1, "2026-12-01");

    const base = screen.getByRole("table", { name: /before any database/ });
    expect(within(base).getByText("$0.10 an hour")).toBeInTheDocument();
    expect(within(base).getByText("$73.00")).toBeInTheDocument();
    expect(within(base).getByText("$0.3328 an hour each")).toBeInTheDocument();
    expect(within(base).getByText("$971.78")).toBeInTheDocument();
    expect(
      within(base).getByText("$0.045 an hour, plus $0.045 per GB through it"),
    ).toBeInTheDocument();
    expect(within(base).getByText("$32.85 before traffic")).toBeInTheDocument();
    expect(within(base).getByText("$0.005 an hour")).toBeInTheDocument();
    expect(within(base).getByText("$3.65")).toBeInTheDocument();
    expect(within(base).getByText("$25.60")).toBeInTheDocument();
    expect(within(base).getByText("$0.023 per GB a month")).toBeInTheDocument();

    const perDatabase = screen.getByRole("table", { name: /each database adds/ });
    expect(
      within(perDatabase).getByText("$0.025 an hour, plus $0.008 per GB through it"),
    ).toBeInTheDocument();
    expect(within(perDatabase).getByText("$18.25 before traffic")).toBeInTheDocument();
    expect(within(perDatabase).getByText("$7.30 for two zones")).toBeInTheDocument();
    expect(within(perDatabase).getByText("$8.00 for 100 GB")).toBeInTheDocument();
    expect(within(perDatabase).getByText("$2.30 for 100 GB")).toBeInTheDocument();

    expect(screen.getByText(/Total before databases: about \$1,107 a month/)).toBeInTheDocument();
    expect(
      screen.getByText(/the setup command with its defaults is about \$1,100 a month/),
    ).toBeInTheDocument();
  });

  it("dates the prices with the day the file was generated", async () => {
    await renderPage(usEast1, "2027-03-15");

    expect(screen.getByText(/on-demand prices checked 2027-03-15/)).toBeInTheDocument();
  });

  it("follows the file when a price changes", async () => {
    await renderPage({ ...usEast1, natGatewayHour: 0.05 }, "2026-12-01");

    const base = screen.getByRole("table", { name: /before any database/ });
    expect(
      within(base).getByText("$0.05 an hour, plus $0.045 per GB through it"),
    ).toBeInTheDocument();
    expect(within(base).getByText("$36.50 before traffic")).toBeInTheDocument();
  });

  it("prices a managed environment of the default size, with EKS extended support", async () => {
    await renderPage(usEast1, "2026-12-01");

    const managed = screen.getByRole("table", { name: /managed environment of the default size/ });
    expect(
      within(managed).getByText("EKS control plane (Kubernetes 1.33, extended support)"),
    ).toBeInTheDocument();
    expect(within(managed).getByText("$0.60 an hour")).toBeInTheDocument();
    expect(within(managed).getByText("$438.00")).toBeInTheDocument();
    expect(within(managed).getByText("$0.192 an hour each")).toBeInTheDocument();
    expect(within(managed).getByText("$420.48")).toBeInTheDocument();
    expect(within(managed).getByText("3 × 20 GB")).toBeInTheDocument();
    expect(within(managed).getByText("$4.80")).toBeInTheDocument();

    expect(screen.getByText(/Total before databases: about \$900 a month/)).toBeInTheDocument();
    expect(
      screen.getByText(/a managed environment of the default size is\s+about \$900 a month/),
    ).toBeInTheDocument();
  });

  it("refuses to render without the node price it describes", async () => {
    await expect(renderPage({ ...usEast1, nodeHour: {} }, "2026-12-01")).rejects.toThrow(
      "t3.2xlarge",
    );
  });
});
