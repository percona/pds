import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { SiteFooter } from "./site-footer";

describe("SiteFooter", () => {
  it("links the two Percona blog posts that introduce PDS", () => {
    render(<SiteFooter />);

    const learnMore = screen.getByRole("navigation", { name: "Learn more" });
    const hrefs = within(learnMore)
      .getAllByRole("link")
      .map((link) => link.getAttribute("href"));

    expect(hrefs).toEqual([
      "https://www.percona.com/blog/percona-database-service-pds/",
      "https://www.percona.com/blog/percona-database-service-open-source/",
    ]);
  });
});
