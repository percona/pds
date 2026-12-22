import { screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppRoutes } from "@/routes";
import { renderWithProviders } from "@/test/utils";

// The guide is read after a disconnect, when the environments list no longer has
// the environment in it. It must render from the route alone.
async function renderGuide(route: string) {
  vi.stubGlobal(
    "fetch",
    vi.fn(() =>
      Promise.resolve(
        new Response(JSON.stringify({ hub: true, environments: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    ),
  );
  renderWithProviders(<AppRoutes />, { route });
  await screen.findByRole("heading", { level: 1, name: "Remove a local environment" });
}

function commands(): string[] {
  return [...document.querySelectorAll("pre")].map((pre) => pre.textContent ?? "");
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Local cleanup guide", () => {
  it("offers deleting the Kubernetes cluster or only what the join installed", async () => {
    await renderGuide("/environments/laptop/local-cleanup?namespace=databases");

    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual([
      "What is lost",
      "Delete the whole Kubernetes cluster",
      "Or keep the Kubernetes cluster and remove PDS",
      "Disconnect the environment",
    ]);
    expect(screen.getByText("Irreversible")).toBeInTheDocument();
    const all = commands().join("\n");
    expect(all).toContain("kind delete cluster --name");
    expect(all).toContain("helm uninstall pds --namespace everest-system");
    expect(all).toContain("--namespace databases");
    expect(all).not.toMatch(/aws|eksctl|--delete/);
  });

  it("deletes the databases before what runs them", async () => {
    await renderGuide("/environments/laptop/local-cleanup?namespace=databases");

    const all = commands().join("\n");
    expect(all.indexOf("instances.core.openeverest.io")).toBeGreaterThan(-1);
    expect(all.indexOf("instances.core.openeverest.io")).toBeLessThan(
      all.indexOf("helm uninstall"),
    );
  });

  it("checks the saved context before each command that deletes from the Kubernetes cluster", async () => {
    await renderGuide("/environments/laptop/local-cleanup?namespace=databases");

    const deleting = commands().filter((command) => /kubectl delete|helm uninstall/.test(command));
    expect(deleting).toHaveLength(2);
    for (const command of deleting) {
      expect(command).toMatch(
        /^\[ "\$\(kubectl config current-context\)" = "\$\{CONTEXT:\?\}" \] &&/,
      );
    }
  });

  it("shows no commands for a namespace that is not one", async () => {
    await renderGuide("/environments/laptop/local-cleanup?namespace=a%3Brm");

    expect(commands()).toEqual([]);
  });
});
