import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useLocation } from "react-router";
import { awsPricesGeneratedOn } from "@/lib/aws-prices";
import { AppRoutes } from "@/routes";
import { renderWithProviders } from "@/test/utils";

function LocationProbe() {
  const location = useLocation();

  return <p data-testid="location">{`${location.pathname}${location.search}`}</p>;
}

function account(overrides: Record<string, unknown> = {}) {
  return {
    id: "cc_1",
    accountId: "123456789012",
    alias: "payments",
    state: "ready",
    allowedRegions: ["eu-west-1", "us-east-1"],
    stackRegion: "eu-west-1",
    templateVersion: 1,
    latestTemplateVersion: 1,
    createdAt: "2026-11-01T00:00:00Z",
    environments: [],
    ...overrides,
  };
}

type Call = { path: string; init?: RequestInit };

function stubApi(accounts: unknown[], create?: () => Response) {
  const calls: Call[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input).split("?")[0];
      calls.push({ path, init });
      const json = (value: unknown, status = 200) =>
        new Response(JSON.stringify(value), {
          status,
          headers: { "Content-Type": "application/json" },
        });
      if (path === "/api/environments") {
        return Promise.resolve(
          json({ hub: true, environments: [{ name: "taken", status: "connected" }] }),
        );
      }
      if (path === "/api/cloud-connections" && init?.method === "GET") {
        return Promise.resolve(json({ cloudConnections: accounts }));
      }
      if (/^\/api\/cloud-connections\/[^/]+\/environments$/.test(path)) {
        return Promise.resolve(
          create?.() ??
            json({ environment: { name: "orders", status: "pending" }, run: { id: 1 } }, 202),
        );
      }
      if (path === "/api/cloud-connection-tokens") {
        return Promise.resolve(
          json(
            { id: "tok", command: "curl connect --token ccn_1", expiresAt: "", allowedRegions: [] },
            201,
          ),
        );
      }
      if (path === "/api/connect") {
        return Promise.resolve(
          json({ hubUrl: "https://hub.example", gitUrl: "https://git.example" }),
        );
      }

      return Promise.resolve(json({}));
    }),
  );

  return calls;
}

afterEach(() => vi.unstubAllGlobals());

async function name(user: ReturnType<typeof userEvent.setup>, value: string) {
  await user.type(await screen.findByLabelText("Environment name"), value);
}

async function pickSize(user: ReturnType<typeof userEvent.setup>, label: string) {
  await user.click(await screen.findByRole("radio", { name: new RegExp(`^${label}`) }));
}

const spot = () => screen.getByRole("checkbox", { name: "Use Spot instances" });

function createdBody(calls: Call[]) {
  const post = calls.find((call) => call.path === "/api/cloud-connections/cc_1/environments");

  return JSON.parse(String(post?.init?.body));
}

describe("Create an environment", () => {
  it("builds the environment in an AWS account by default, in five steps", async () => {
    stubApi([account()]);

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });

    for (const title of [
      "1. Name this environment",
      "2. Choose the AWS account",
      "3. Choose the region",
      "4. Choose the size",
      "5. Review and create",
    ]) {
      expect(await screen.findByRole("heading", { name: title })).toBeInTheDocument();
    }
    const modes = screen.getByRole("navigation", { name: "How to create it" });
    expect(
      within(modes).getByRole("link", { name: "PDS creates it in your AWS account" }),
    ).toHaveAttribute("aria-current", "page");
    expect(within(modes).getByRole("link", { name: "Run a command yourself" })).toHaveAttribute(
      "href",
      "/environments/new?mode=command",
    );
  });

  it("says what PDS builds and that AWS bills for it before creating", async () => {
    stubApi([account()]);
    const user = userEvent.setup();

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });

    expect(
      await screen.findByText("Choose a connected AWS account to see what PDS will create."),
    ).toBeInTheDocument();
    await user.click(await screen.findByRole("radio", { name: /payments/ }));

    const built = screen.getByRole("list", { name: "What PDS builds" });
    expect(built).toHaveTextContent(/EKS cluster/);
    expect(built).toHaveTextContent(/S3 bucket for backups/);
    expect(screen.getByText(/AWS bills you for it until you delete the environment/)).toBeVisible();
    expect(screen.queryByText(/--local/)).not.toBeInTheDocument();
    expect(screen.queryByText(/already run/)).not.toBeInTheDocument();
  });

  it("keeps the command path one switch away, carrying the name", async () => {
    stubApi([]);
    const user = userEvent.setup();

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    await name(user, "orders");
    await user.click(screen.getByRole("link", { name: "Run a command yourself" }));

    expect(await screen.findByRole("heading", { name: "2. Run this command" })).toBeInTheDocument();
    expect(screen.getByLabelText("Environment name")).toHaveValue("orders");
    expect(
      screen.getByRole("link", { name: "PDS creates it in your AWS account" }),
    ).toHaveAttribute("href", "/environments/new?name=orders");
  });

  it("offers the command itself when the Team has no AWS account yet", async () => {
    stubApi([]);

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });

    const step = (
      await screen.findByRole("heading", { name: "2. Choose the AWS account" })
    ).closest("section") as HTMLElement;
    expect(await within(step).findByRole("button", { name: "Create command" })).toBeInTheDocument();
    expect(
      screen.getByText("Choose a connected AWS account to pick a region."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create environment" })).toBeDisabled();
  });

  it("lists the accounts, and a broken one opens its fix in place", async () => {
    stubApi([
      account(),
      account({
        id: "cc_2",
        alias: "labs",
        accountId: "210987654321",
        state: "unreachable",
        reason: "PDS cannot assume the role.",
      }),
    ]);
    const user = userEvent.setup();

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    await user.click(await screen.findByRole("radio", { name: /labs/ }));

    expect(screen.getByText("PDS cannot assume the role.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create command" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create environment" })).toBeDisabled();
  });

  it("connects another account last, and offers the command", async () => {
    stubApi([account()]);
    const user = userEvent.setup();

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    const radios = within(
      await screen.findByRole("radiogroup", { name: "AWS account" }),
    ).getAllByRole("radio");
    expect(radios.at(-1)).toHaveAccessibleName(/Connect another AWS account/);
    await user.click(radios.at(-1) as HTMLElement);

    expect(screen.getByRole("button", { name: "Create command" })).toBeInTheDocument();
  });

  it("creates the environment in the chosen account and region, then opens it to show its progress", async () => {
    const calls = stubApi([account()]);
    const user = userEvent.setup();

    renderWithProviders(
      <>
        <AppRoutes />
        <LocationProbe />
      </>,
      { route: "/environments/new" },
    );
    await name(user, "orders");
    await user.click(await screen.findByRole("radio", { name: /payments/ }));
    await user.selectOptions(screen.getByLabelText("Region"), "us-east-1");
    await pickSize(user, "Small");
    await user.click(screen.getByRole("button", { name: "Create environment" }));

    await waitFor(() =>
      expect(calls.some((call) => call.path === "/api/cloud-connections/cc_1/environments")).toBe(
        true,
      ),
    );
    const post = calls.find((call) => call.path === "/api/cloud-connections/cc_1/environments");
    expect(JSON.parse(String(post?.init?.body))).toEqual({
      name: "orders",
      region: "us-east-1",
      nodeType: "m6i.large",
      nodeCount: 3,
    });
    await waitFor(() =>
      expect(screen.getByTestId("location")).toHaveTextContent("/environments/orders"),
    );
  });

  it("offers every region for an account that may build anywhere", async () => {
    const calls = stubApi([account({ allowedRegions: ["*"] })]);
    const user = userEvent.setup();
    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    await name(user, "orders");
    await user.click(await screen.findByRole("radio", { name: /payments/ }));
    expect(screen.getByRole("option", { name: "ap-southeast-2" })).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Region"), "ap-southeast-2");
    await pickSize(user, "Medium");
    await user.click(screen.getByRole("button", { name: "Create environment" }));
    await waitFor(() =>
      expect(calls.some((call) => call.path === "/api/cloud-connections/cc_1/environments")).toBe(
        true,
      ),
    );
    const post = calls.find((call) => call.path === "/api/cloud-connections/cc_1/environments");
    expect(JSON.parse(String(post?.init?.body))).toEqual({
      name: "orders",
      region: "ap-southeast-2",
      nodeType: "m6i.xlarge",
      nodeCount: 3,
    });
  });
  it("starts from the account a connect page handed over", async () => {
    stubApi([account(), account({ id: "cc_2", alias: "labs", accountId: "210987654321" })]);

    renderWithProviders(<AppRoutes />, { route: "/environments/new?account=cc_2" });

    expect(await screen.findByRole("radio", { name: /labs/ })).toBeChecked();
  });

  it("refuses a name that is taken or not a name, before anything is sent", async () => {
    stubApi([account()]);
    const user = userEvent.setup();

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    await user.click(await screen.findByRole("radio", { name: /payments/ }));
    await name(user, "taken");

    expect(
      await screen.findByText("An environment with that name already exists. Pick another."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create environment" })).toBeDisabled();
  });

  it("shows why the control plane refused and keeps the form", async () => {
    stubApi(
      [account()],
      () =>
        new Response(
          JSON.stringify({
            code: "ErrConflict",
            message:
              "This AWS account is not ready. Open it, check the connection, then try again.",
          }),
          { status: 409, headers: { "Content-Type": "application/json" } },
        ),
    );
    const user = userEvent.setup();

    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    await name(user, "orders");
    await user.click(await screen.findByRole("radio", { name: /payments/ }));
    await pickSize(user, "Medium");
    await user.click(screen.getByRole("button", { name: "Create environment" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("This AWS account is not ready");
    expect(screen.getByRole("heading", { name: "5. Review and create" })).toBeInTheDocument();
  });
});

describe("Choose the size", () => {
  async function open(user: ReturnType<typeof userEvent.setup>) {
    const calls = stubApi([account()]);
    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    await name(user, "orders");
    await user.click(await screen.findByRole("radio", { name: /payments/ }));

    return calls;
  }

  it("selects nothing and keeps Create off until a size is picked", async () => {
    const user = userEvent.setup();
    await open(user);

    const sizes = within(screen.getByRole("radiogroup", { name: "Size" })).getAllByRole("radio");
    expect(sizes).toHaveLength(4);
    ["Small", "Medium", "Large", "Custom"].forEach((label, index) => {
      expect(sizes[index]).toHaveAccessibleName(new RegExp(`^${label}`));
    });
    for (const radio of sizes) {
      expect(radio).not.toBeChecked();
    }
    expect(screen.getByRole("button", { name: "Create environment" })).toBeDisabled();
    expect(screen.getByText("Choose a size to create the environment.")).toBeInTheDocument();

    await pickSize(user, "Large");

    expect(screen.getByRole("button", { name: "Create environment" })).toBeEnabled();
  });

  it("sends the picked size with the create", async () => {
    const user = userEvent.setup();
    const calls = await open(user);

    await pickSize(user, "Large");
    await user.click(screen.getByRole("button", { name: "Create environment" }));

    await waitFor(() =>
      expect(createdBody(calls)).toEqual({
        name: "orders",
        region: "eu-west-1",
        nodeType: "m6i.2xlarge",
        nodeCount: 3,
      }),
    );
  });

  it("keeps Advanced closed, starting from the picked size", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Small");

    const advanced = screen.getByText("Advanced").closest("details") as HTMLDetailsElement;
    expect(advanced.open).toBe(false);
    expect(screen.getByLabelText("Node size")).toHaveValue("m6i.large");
    expect(screen.getByLabelText("Node count")).toHaveValue("3");
    expect(screen.getByRole("option", { name: "m6i.xlarge: 4 vCPU, 16 GiB" })).toBeInTheDocument();
    const counts = within(screen.getByLabelText("Node count")).getAllByRole("option");
    expect(counts.map((option) => option.textContent)).toEqual([
      "3",
      "4",
      "5",
      "6",
      "7",
      "8",
      "9",
      "10",
      "11",
      "12",
    ]);
  });

  it("turns the size into Custom when the node size or count is edited, and sends it", async () => {
    const user = userEvent.setup();
    const calls = await open(user);
    await pickSize(user, "Small");

    await user.selectOptions(screen.getByLabelText("Node count"), "6");

    expect(screen.getByRole("radio", { name: /^Custom/ })).toBeChecked();
    expect(screen.getByRole("radio", { name: /^Small/ })).not.toBeChecked();
    expect(screen.getByLabelText("Node size")).toHaveValue("m6i.large");

    await user.selectOptions(screen.getByLabelText("Node size"), "r7i.xlarge");
    await user.click(screen.getByRole("button", { name: "Create environment" }));

    await waitFor(() =>
      expect(createdBody(calls)).toMatchObject({ nodeType: "r7i.xlarge", nodeCount: 6 }),
    );
  });

  it("starts Custom from today's default when Advanced is edited before a size is picked", async () => {
    const user = userEvent.setup();
    await open(user);

    expect(screen.getByLabelText("Node size")).toHaveValue("m6i.xlarge");
    await user.selectOptions(screen.getByLabelText("Node count"), "4");

    expect(screen.getByRole("radio", { name: /^Custom/ })).toBeChecked();
    expect(screen.getByRole("button", { name: "Create environment" })).toBeEnabled();
  });

  describe("Spot instances", () => {
    it("is an opt-in under Advanced, off by default, with what it means and what it risks", async () => {
      const user = userEvent.setup();
      await open(user);

      const advanced = screen.getByText("Advanced").closest("details") as HTMLDetailsElement;
      expect(advanced).toContainElement(spot());
      expect(spot()).not.toBeChecked();
      const help = spot().getAttribute("aria-describedby") ?? "";
      const words = document.getElementById(help)?.textContent ?? "";
      expect(words).toContain("spare capacity at a large discount");
      expect(words).toContain("about two minutes");
      expect(words).toContain("Databases on that node restart");
      expect(words).toContain(
        "a database with one member is unavailable until a replacement node is ready",
      );
      expect(words).toContain("Use it for testing");
    });

    it.each(["Small", "Medium", "Large"])(
      "is available for the %s size without turning it into Custom",
      async (label) => {
        const user = userEvent.setup();
        await open(user);

        await pickSize(user, label);
        await user.click(spot());

        expect(spot()).toBeChecked();
        expect(screen.getByRole("radio", { name: new RegExp(`^${label}`) })).toBeChecked();
        expect(screen.getByRole("radio", { name: /^Custom/ })).not.toBeChecked();
      },
    );

    it("sends capacityType SPOT with the picked size", async () => {
      const user = userEvent.setup();
      const calls = await open(user);

      await pickSize(user, "Medium");
      await user.click(spot());
      await user.click(screen.getByRole("button", { name: "Create environment" }));

      await waitFor(() =>
        expect(createdBody(calls)).toEqual({
          name: "orders",
          region: "eu-west-1",
          nodeType: "m6i.xlarge",
          nodeCount: 3,
          capacityType: "SPOT",
        }),
      );
    });

    it("can be chosen before a size, and is kept when the size changes or Advanced is edited", async () => {
      const user = userEvent.setup();
      const calls = await open(user);

      await user.click(spot());
      await pickSize(user, "Small");
      await pickSize(user, "Large");
      await user.selectOptions(screen.getByLabelText("Node count"), "5");

      expect(spot()).toBeChecked();
      expect(screen.getByRole("radio", { name: /^Custom/ })).toBeChecked();
      await user.click(screen.getByRole("button", { name: "Create environment" }));

      await waitFor(() =>
        expect(createdBody(calls)).toEqual({
          name: "orders",
          region: "eu-west-1",
          nodeType: "m6i.2xlarge",
          nodeCount: 5,
          capacityType: "SPOT",
        }),
      );
    });

    it("sends the request it sends today once Spot is turned off again", async () => {
      const user = userEvent.setup();
      const calls = await open(user);

      await pickSize(user, "Small");
      await user.click(spot());
      await user.click(spot());
      await user.click(screen.getByRole("button", { name: "Create environment" }));

      await waitFor(() =>
        expect(createdBody(calls)).toEqual({
          name: "orders",
          region: "eu-west-1",
          nodeType: "m6i.large",
          nodeCount: 3,
        }),
      );
    });

    it("leaves what fits on a size as it was", async () => {
      const user = userEvent.setup();
      await open(user);
      await pickSize(user, "Small");
      await user.click(spot());

      const plus = screen.getByRole("button", { name: "Add a Dev MySQL database" });
      await user.click(plus);
      await user.click(plus);
      await user.click(plus);

      expect(screen.getByLabelText("Dev MySQL databases planned")).toHaveTextContent("3");
      expect(plus).toBeDisabled();
    });

    it("names the nodes as Spot nodes in what PDS builds", async () => {
      const user = userEvent.setup();
      await open(user);
      await pickSize(user, "Medium");

      const built = screen.getByRole("list", { name: "What PDS builds" });
      expect(built).toHaveTextContent("a node group of 3 m6i.xlarge worker nodes (4 vCPU");

      await user.click(spot());

      expect(built).toHaveTextContent(
        "a node group of 3 m6i.xlarge Spot worker nodes (4 vCPU and 16 GiB each)",
      );
    });
  });

  it("asks for a size before it shows the counters", async () => {
    const user = userEvent.setup();
    await open(user);

    expect(
      screen.getByText("Choose a size to see how many databases fit on it."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("table", { name: "Databases to plan for" })).not.toBeInTheDocument();
  });

  it("lays out Dev, Staging and Prod against each engine, all starting at zero", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Medium");

    const grid = screen.getByRole("table", { name: "Databases to plan for" });
    const headers = within(grid)
      .getAllByRole("columnheader")
      .map((cell) => cell.textContent);
    expect(headers).toEqual(["Profile", "MySQL", "PostgreSQL", "MongoDB"]);
    const rows = within(grid).getAllByRole("row").slice(1);
    expect(rows.map((row) => within(row).getAllByRole("cell")[0].textContent)).toEqual([
      "Dev",
      "Staging",
      "Prod",
    ]);
    const planned = within(grid).getAllByLabelText(/databases planned$/);
    expect(planned.map((cell) => cell.textContent)).toEqual(Array(9).fill("0"));
  });

  it("turns plus off when one more database would not fit", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Small");

    const plus = screen.getByRole("button", { name: "Add a Dev MySQL database" });
    await user.click(plus);
    await user.click(plus);
    await user.click(plus);

    expect(screen.getByLabelText("Dev MySQL databases planned")).toHaveTextContent("3");
    expect(plus).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add a Staging MySQL database" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add a Prod PostgreSQL database" })).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Remove a Dev MySQL database" }));

    expect(plus).toBeEnabled();
  });

  it("trims the biggest databases when a smaller size leaves less room, and says what went", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Large");
    await user.click(screen.getByRole("button", { name: "Add a Prod MySQL database" }));
    await user.click(screen.getByRole("button", { name: "Add a Staging MySQL database" }));

    await pickSize(user, "Medium");

    expect(screen.getByRole("status")).toHaveTextContent(
      "Removed 1 Prod MySQL database because the new size has less room.",
    );
    expect(screen.getByLabelText("Prod MySQL databases planned")).toHaveTextContent("0");
    expect(screen.getByLabelText("Staging MySQL databases planned")).toHaveTextContent("1");
  });

  it("names the size's vCPUs in what PDS checks first", async () => {
    const user = userEvent.setup();
    await open(user);

    expect(
      screen.getByText(/the On-Demand Standard vCPUs of the size you choose/),
    ).toBeInTheDocument();

    await pickSize(user, "Large");

    const checks = screen.getByText(/Before it builds anything/);
    expect(checks).toHaveTextContent("one Elastic IP address and 24 On-Demand Standard vCPUs");
    expect(checks).not.toHaveTextContent("12 On-Demand");
    expect(screen.getByRole("list", { name: "What PDS builds" })).toHaveTextContent(
      "a node group of 3 m6i.2xlarge worker nodes (8 vCPU and 32 GiB each)",
    );
  });
});

const estimate = () => screen.getByRole("region", { name: "Estimated cost" });
const rows = () =>
  within(within(estimate()).getByRole("list", { name: "Cost breakdown" }))
    .getAllByRole("listitem")
    .map((row) => row.textContent);

describe("The monthly estimate", () => {
  async function open(user: ReturnType<typeof userEvent.setup>) {
    stubApi([
      account({
        allowedRegions: ["us-west-2", "sa-east-1", "ap-south-1"],
        stackRegion: "us-west-2",
      }),
    ]);
    renderWithProviders(<AppRoutes />, { route: "/environments/new" });
    await name(user, "orders");
    await user.click(await screen.findByRole("radio", { name: /payments/ }));
  }

  it("checks the Spot vCPU quota when Spot nodes are chosen", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Large");
    await user.click(spot());

    const checks = screen.getByText(/Before it builds anything/);
    expect(checks).toHaveTextContent("one Elastic IP address and 24 Spot Standard vCPUs");
    expect(checks).not.toHaveTextContent("On-Demand Standard");
  });
  it("asks for a size before it shows a total", async () => {
    const user = userEvent.setup();
    await open(user);

    expect(
      within(estimate()).getByText("Choose a size to see what it costs each month."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/^About \$/)).not.toBeInTheDocument();
  });

  it.each([
    ["Small", "About $324.54 a month"],
    ["Medium", "About $534.78 a month"],
    ["Large", "About $955.26 a month"],
  ])("totals a %s environment in us-west-2 with no databases", async (size, total) => {
    const user = userEvent.setup();
    await open(user);

    await pickSize(user, size);

    expect(within(estimate()).getByText(total)).toHaveClass("font-mono");
    expect(rows()).toHaveLength(4);
    expect(estimate()).toHaveTextContent(
      `List prices for us-west-2 as of ${awsPricesGeneratedOn}. Excludes backups, data transfer and load balancers.`,
    );
  });

  it("lists what the total is made of", async () => {
    const user = userEvent.setup();
    await open(user);

    await pickSize(user, "Medium");

    expect(rows()).toEqual([
      "EKS control plane1 × $0.10 an hour$73.00",
      "Nodes3 × m6i.xlarge at $0.192 an hour$420.48",
      "Node disks3 × 20 GB at $0.08 per GB a month$4.80",
      "NAT gateway and its public IP1 × $0.045 an hour, plus $0.005 an hour for its public IPv4 address$36.50",
    ]);
  });

  it("follows every edit of the node size and count under Advanced", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Medium");

    await user.selectOptions(screen.getByLabelText("Node count"), "6");
    expect(within(estimate()).getByText("About $960.06 a month")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Node size"), "r7i.xlarge");
    expect(within(estimate()).getByText("About $1,278.05 a month")).toBeInTheDocument();
  });

  it("prices the databases planned, and drops what a smaller size trims", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Large");
    await user.click(screen.getByRole("button", { name: "Add a Prod MySQL database" }));
    expect(within(estimate()).getByText("About $1,015.26 a month")).toBeInTheDocument();
    expect(rows().at(-1)).toBe("Planned database disks750 GB at $0.08 per GB a month$60.00");

    await user.click(screen.getByRole("button", { name: "Add a Staging MySQL database" }));
    expect(within(estimate()).getByText("About $1,039.26 a month")).toBeInTheDocument();

    await pickSize(user, "Medium");

    expect(within(estimate()).getByText("About $558.78 a month")).toBeInTheDocument();
    expect(rows().at(-1)).toBe("Planned database disks300 GB at $0.08 per GB a month$24.00");
  });

  it("keeps the on-demand numbers for Spot nodes and says so under the total", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Medium");
    expect(within(estimate()).queryByText(/priced at on-demand rates/)).not.toBeInTheDocument();

    await user.click(spot());

    expect(within(estimate()).getByText("About $534.78 a month")).toBeInTheDocument();
    expect(rows()[1]).toBe("Nodes3 × m6i.xlarge at the on-demand rate of $0.192 an hour$420.48");
    expect(within(estimate()).getByText(/priced at on-demand rates/)).toHaveTextContent(
      "Nodes are priced at on-demand rates. Spot nodes usually cost well below that, so treat this total as a ceiling.",
    );

    await user.click(spot());

    expect(within(estimate()).queryByText(/priced at on-demand rates/)).not.toBeInTheDocument();
    expect(rows()[1]).toBe("Nodes3 × m6i.xlarge at $0.192 an hour$420.48");
  });

  it("says nothing about Spot prices where the price file does not cover the region", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Medium");
    await user.click(spot());

    await user.selectOptions(screen.getByLabelText("Region"), "ap-south-1");

    expect(within(estimate()).queryByText(/priced at on-demand rates/)).not.toBeInTheDocument();
    expect(rows()[1]).toBe("Nodes3 × m6i.xlargeNot priced");
  });

  it("follows the region, and says plainly when the price file does not cover it", async () => {
    const user = userEvent.setup();
    await open(user);
    await pickSize(user, "Medium");

    await user.selectOptions(screen.getByLabelText("Region"), "sa-east-1");
    expect(within(estimate()).getByText("About $823.80 a month")).toBeInTheDocument();
    expect(estimate()).toHaveTextContent("List prices for sa-east-1");

    await user.selectOptions(screen.getByLabelText("Region"), "ap-south-1");
    expect(screen.queryByText(/^About \$/)).not.toBeInTheDocument();
    expect(
      within(estimate()).getByText(
        "Prices for ap-south-1 are not available yet, so the rows show quantities without prices.",
      ),
    ).toBeInTheDocument();
    expect(rows()).toEqual([
      "EKS control plane1 EKS control planeNot priced",
      "Nodes3 × m6i.xlargeNot priced",
      "Node disks3 × 20 GBNot priced",
      "NAT gateway and its public IP1 NAT gateway and its public IPv4 addressNot priced",
    ]);
    expect(estimate()).not.toHaveTextContent("List prices for");
    expect(screen.getByRole("button", { name: "Create environment" })).toBeEnabled();
  });
});
