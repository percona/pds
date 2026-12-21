/** The public origin every canonical link, sitemap entry and social card names. */
export const siteOrigin = "https://pds.percona.com";

export type PageId = "home" | "cost" | "rds" | "byoc" | "alternatives" | "agents" | "slack";

export type Page = {
  id: PageId;
  /** The URL path, with a trailing slash for every page but the root. */
  path: string;
  /** The document title: 30 to 60 characters, so results show it whole. */
  title: string;
  /** The meta description: 120 to 160 characters, for the same reason. */
  description: string;
  /** The label internal links use. */
  label: string;
};

export const pages: readonly Page[] = [
  {
    id: "home",
    path: "/",
    title: "Percona Database Service: MySQL, PostgreSQL, MongoDB on EKS",
    description:
      "Open source MySQL, PostgreSQL, and MongoDB on Amazon EKS in your AWS account, set up from one command, with S3 backups and AI agent tools. In technical preview.",
    label: "Home",
  },
  {
    id: "cost",
    path: "/cost-on-aws/",
    title: "What Percona Database Service costs on AWS",
    description:
      "The AWS resources PDS creates in your account, what each one costs in us-east-1, a sample monthly total, and how to bring it down. Prices checked 2026-12-01.",
    label: "Cost on AWS",
  },
  {
    id: "rds",
    path: "/pds-vs-amazon-rds/",
    title: "Percona Database Service vs Amazon RDS",
    description:
      "Where your data and control sit, engines, backups, failover, lock-in, cost and support, compared for PDS and Amazon RDS, with when RDS is the better choice.",
    label: "PDS vs Amazon RDS",
  },
  {
    id: "byoc",
    path: "/byoc/",
    title: "Bring your own cloud MySQL and PostgreSQL with PDS",
    description:
      "What runs in your AWS account, what the PDS control plane holds, and what happens when you disconnect: bring your own cloud databases on Amazon EKS.",
    label: "Bring your own cloud",
  },
  {
    id: "alternatives",
    path: "/alternatives/",
    title: "PDS vs Aiven BYOC, PlanetScale Managed and Crunchy Bridge",
    description:
      "How PDS compares with Aiven BYOC, PlanetScale Managed and Crunchy Bridge for MySQL and PostgreSQL in your own cloud account, with honest trade-offs.",
    label: "Alternatives",
  },
  {
    id: "agents",
    path: "/ai-agents/",
    title: "Manage MySQL and PostgreSQL from Claude Code and Cursor",
    description:
      "The PDS MCP server and Claude Code plugin let AI agents create, scale, back up and restore your databases, with every change limited to what you allow.",
    label: "AI agents",
  },
  {
    id: "slack",
    path: "/slack-data-handling/",
    title: "PDS for Slack: data handling and privacy",
    description:
      "How PDS for Slack handles your data: your own model provider and key, 24 hour retention, one workspace per organization, where it runs, and no training.",
    label: "Slack data handling",
  },
];

export function pageById(id: PageId): Page {
  const page = pages.find((p) => p.id === id);
  if (!page) throw new Error(`no page ${id}`);
  return page;
}

/** The page a request path serves, or undefined for a path with no page. */
export function pageForPath(path: string): Page | undefined {
  const directory = path.replace(/index\.html$/, "");
  const normalized = directory.endsWith("/") ? directory : `${directory}/`;
  return pages.find((p) => p.path === normalized);
}

export function canonicalUrl(page: Page): string {
  return `${siteOrigin}${page.path}`;
}
