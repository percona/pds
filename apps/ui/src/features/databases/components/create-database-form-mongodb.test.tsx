import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { CreateDatabaseForm } from "@/features/databases";
import { renderWithProviders } from "@/test/utils";

const mongodbNameError =
  "Use 22 characters or fewer for MongoDB. Its members' object names are built from it.";

function submitButton() {
  return screen.getByRole("button", { name: "Create database" });
}

describe("CreateDatabaseForm with MongoDB offered", () => {
  it("starts MongoDB inside the Kubernetes cluster and offers private and public", async () => {
    renderWithProviders(<CreateDatabaseForm environment="spoke-a" onSubmit={vi.fn()} />);

    await userEvent.click(screen.getByRole("radio", { name: /MongoDB/ }));
    const group = screen.getByRole("radiogroup", { name: "Access" });
    expect(group).toContainElement(screen.getByRole("radio", { name: "Kubernetes cluster" }));
    expect(screen.getByRole("radio", { name: "Kubernetes cluster" })).toBeChecked();
    expect(screen.getByRole("radio", { name: "Private" })).not.toBeChecked();
    expect(
      screen.getByText("Reachable only from inside the Kubernetes cluster."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/load balancer/)).not.toBeInTheDocument();
  });

  it("says how many load balancers private access adds for the profile", async () => {
    renderWithProviders(<CreateDatabaseForm environment="spoke-a" onSubmit={vi.fn()} />);

    await userEvent.click(screen.getByRole("radio", { name: /MongoDB/ }));
    await userEvent.click(screen.getByRole("radio", { name: "Private" }));
    expect(
      screen.getByText(
        "Adds one load balancer per member, 1 in all, in your cloud account, billed by your cloud provider.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText(/does not follow a failover/)).toBeInTheDocument();

    await userEvent.click(screen.getByRole("radio", { name: /Staging/ }));
    expect(
      screen.getByText(
        "Adds one load balancer per member, 3 in all, in your cloud account, billed by your cloud provider.",
      ),
    ).toBeInTheDocument();
  });

  it("sends public access and the allowed addresses for MongoDB", async () => {
    const onSubmit = vi.fn();
    renderWithProviders(<CreateDatabaseForm environment="spoke-a" onSubmit={onSubmit} />);

    await userEvent.click(screen.getByRole("radio", { name: /MongoDB/ }));
    await userEvent.click(screen.getByRole("radio", { name: "Public" }));
    await userEvent.clear(screen.getByLabelText("Allowed addresses"));
    await userEvent.type(screen.getByLabelText("Allowed addresses"), "203.0.113.7/32");
    await userEvent.type(screen.getByLabelText("Name"), "orders");
    await waitFor(() => expect(submitButton()).toBeEnabled());
    await userEvent.click(submitButton());

    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({
        name: "orders",
        environment: "spoke-a",
        engine: "mongodb",
        profile: "dev",
        access: "public",
        sourceRanges: ["203.0.113.7/32"],
      }),
    );
  });

  it("goes back to private when another engine is picked", async () => {
    renderWithProviders(<CreateDatabaseForm environment="spoke-a" onSubmit={vi.fn()} />);

    await userEvent.click(screen.getByRole("radio", { name: /MongoDB/ }));
    await userEvent.click(screen.getByRole("radio", { name: /MySQL/ }));

    expect(screen.queryByRole("radio", { name: "Kubernetes cluster" })).not.toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "Private" })).toBeChecked();
  });

  it("sends no access for MongoDB inside the Kubernetes cluster", async () => {
    const onSubmit = vi.fn();
    renderWithProviders(<CreateDatabaseForm environment="spoke-a" onSubmit={onSubmit} />);

    await userEvent.click(screen.getByRole("radio", { name: /MongoDB/ }));
    await userEvent.type(screen.getByLabelText("Name"), "orders");
    await waitFor(() => expect(submitButton()).toBeEnabled());
    await userEvent.click(submitButton());

    await waitFor(() =>
      expect(onSubmit).toHaveBeenCalledWith({
        name: "orders",
        environment: "spoke-a",
        engine: "mongodb",
        profile: "dev",
      }),
    );
  });

  it("starts MongoDB inside the Kubernetes cluster after a public choice for another engine", async () => {
    const onSubmit = vi.fn();
    renderWithProviders(<CreateDatabaseForm environment="spoke-a" onSubmit={onSubmit} />);

    await userEvent.click(screen.getByRole("radio", { name: "Public" }));
    await userEvent.click(screen.getByRole("radio", { name: /MongoDB/ }));
    await userEvent.type(screen.getByLabelText("Name"), "orders");
    await userEvent.clear(screen.getByLabelText("Name"));
    await userEvent.type(screen.getByLabelText("Name"), "orders");
    await waitFor(() => expect(submitButton()).toBeEnabled());
    await userEvent.click(submitButton());

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
    expect(onSubmit.mock.calls[0]?.[0]).not.toHaveProperty("access");
    expect(onSubmit.mock.calls[0]?.[0]).not.toHaveProperty("sourceRanges");
  });

  it("refuses a MongoDB name of 23 characters and takes 22", async () => {
    renderWithProviders(<CreateDatabaseForm environment="spoke-a" onSubmit={vi.fn()} />);

    await userEvent.click(screen.getByRole("radio", { name: /MongoDB/ }));
    await userEvent.type(screen.getByLabelText("Name"), "a".repeat(23));
    await userEvent.tab();

    expect(await screen.findByText(mongodbNameError)).toBeInTheDocument();
    expect(submitButton()).toBeDisabled();

    await userEvent.clear(screen.getByLabelText("Name"));
    await userEvent.type(screen.getByLabelText("Name"), "a".repeat(22));
    await waitFor(() => expect(submitButton()).toBeEnabled());
  });
});
