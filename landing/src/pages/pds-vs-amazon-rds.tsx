import { Article, ArticleSection, DataTable } from "@/components/article";
import { textLink } from "@/lib/utils";

const rows = [
  [
    "Where the database runs",
    "On an EKS cluster in your AWS account. You can see and reach every node and volume.",
    "On hosts AWS runs for you. You get an endpoint, not the machines.",
  ],
  [
    "Engines",
    "MySQL, PostgreSQL and MongoDB",
    "MySQL, PostgreSQL, MariaDB, Oracle, SQL Server, and Aurora's MySQL and PostgreSQL editions",
  ],
  [
    "Software",
    "Open source: the Percona Operators, OpenEverest and Percona's builds of MySQL, PostgreSQL and MongoDB",
    "AWS's managed builds. Aurora is AWS's own engine",
  ],
  [
    "Backups",
    "Scheduled and on demand, to an S3 bucket in your account. A restore creates a new database",
    "Automated backups with point in time restore, and snapshots",
  ],
  [
    "High availability",
    "Staging and Prod databases run several members across the EKS cluster's nodes",
    "Multi-AZ deployments with automatic failover",
  ],
  [
    "Access and tuning",
    "Full access to the database and its configuration",
    "No superuser, and only the parameters AWS exposes",
  ],
  [
    "Lock-in",
    "Leave at any time: disconnect, and the databases keep running on standard open source",
    "Moving out means a dump and restore, or a replication migration",
  ],
  [
    "Cost model",
    "A fixed environment that many databases share, plus each database's load balancer and storage",
    "Each database instance billed on its own, plus storage, I/O and backups",
  ],
  [
    "Maturity and support",
    "In alpha, with community support. A plan operated by Percona is coming soon",
    "Generally available for years, with AWS support plans",
  ],
] as const;

export function PdsVsRdsPage() {
  return (
    <Article
      eyebrow="Comparison"
      title="Percona Database Service vs Amazon RDS"
      lead="Both give you MySQL and PostgreSQL on AWS without running the database by hand. Amazon RDS runs it on AWS's hosts. PDS runs it on an EKS cluster in your own account, on open source you can keep if you leave."
    >
      <ArticleSection title="Side by side">
        <DataTable
          caption="Percona Database Service compared with Amazon RDS"
          columns={["", "Percona Database Service", "Amazon RDS"]}
          rows={rows}
        />
      </ArticleSection>

      <ArticleSection title="When Amazon RDS is the better choice">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <strong>You run production data today.</strong> PDS is in alpha, with no backward
            compatibility yet. RDS is generally available.
          </li>
          <li>
            <strong>You need one or two small databases.</strong> An RDS instance costs less than
            the environment PDS creates, which is about $1,100 a month before databases.
          </li>
          <li>
            <strong>You need an engine PDS does not run</strong>, such as Oracle, SQL Server or
            Aurora.
          </li>
          <li>
            <strong>You want point in time restore today.</strong> RDS has it built in.
          </li>
        </ul>
      </ArticleSection>

      <ArticleSection title="When PDS fits better">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <strong>You want the database where you can see it</strong>: on nodes and volumes in
            your account, under your own IAM, network and tags.
          </li>
          <li>
            <strong>You want to leave without a migration.</strong> The databases are open source
            MySQL and PostgreSQL on Kubernetes, and they keep running if you disconnect.
          </li>
          <li>
            <strong>You run many databases.</strong> They share one environment, so each new one
            adds only a load balancer and storage.
          </li>
          <li>
            <strong>You want AI agents to manage databases</strong> through an MCP server, with
            every change limited to what you allow. See{" "}
            <a href="/ai-agents/" className={textLink}>
              AI agents
            </a>
            .
          </li>
        </ul>
      </ArticleSection>

      <ArticleSection title="What it costs">
        <p>
          The{" "}
          <a href="/cost-on-aws/" className={textLink}>
            cost on AWS
          </a>{" "}
          page lists every resource PDS creates and its price. For RDS, the{" "}
          <a href="https://aws.amazon.com/rds/pricing/" className={textLink}>
            Amazon RDS pricing page
          </a>{" "}
          has the rate for each instance class and region.
        </p>
      </ArticleSection>
    </Article>
  );
}
