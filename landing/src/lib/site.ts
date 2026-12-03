/** The product name, in full. Prose uses PDS after the first mention. */
export const productName = "Percona Database Service";

/**
 * Where "Sign in" goes: the console, which shares this host under /app/.
 * A build can point it somewhere else. Signup is the first sign in there.
 */
export const consoleUrl = import.meta.env.VITE_CONSOLE_URL || "/app/";

/** Where people write to the PDS team with questions or feedback. */
export const feedbackEmail = "pds@percona.com";

/** The public repository. */
export const githubUrl = "https://github.com/percona/pds";

/** The Percona blog posts that introduce PDS, linked from the footer. */
export const blogPosts = [
  {
    href: "https://www.percona.com/blog/percona-database-service-pds/",
    label: "Introducing Percona® Database Service (PDS)",
  },
  {
    href: "https://www.percona.com/blog/percona-database-service-open-source/",
    label: "Percona® Database Service is now open source",
  },
] as const;

/** In-page anchors, shared by the header nav and the sections they point at. */
export const sectionIds = {
  tryIt: "try-it",
  operations: "operations",
  proof: "proof",
  pricing: "pricing",
  faq: "faq",
} as const;
