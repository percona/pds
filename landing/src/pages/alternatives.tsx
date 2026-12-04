import { Article, ArticleSection, DataTable } from "@/components/article";
import { textLink } from "@/lib/utils";

// Competitor facts come from each vendor's own pages, read on this date.
const checked = "2026-12-01";

const rows = [
  [
    "Percona Database Service",
    "MySQL, PostgreSQL",
    "An EKS cluster in your AWS account",
    "Self service, one command. $0 Yourself plan; AWS bills the resources",
    "In alpha. Open source",
  ],
  [
    "Aiven BYOC",
    "PostgreSQL, MySQL and many more",
    "Your AWS, Google Cloud or Azure account",
    "You connect your AWS, Google Cloud or Azure account; Aiven's account team prices it",
    "Generally available. Aiven operates the services",
  ],
  [
    "PlanetScale Managed",
    "MySQL (Vitess), PostgreSQL",
    "An AWS sub-account, Google Cloud project or Azure subscription you own",
    "Part of the Enterprise plan, through sales",
    "Generally available. PlanetScale operates it",
  ],
  [
    "Crunchy Bridge",
    "PostgreSQL",
    "Hosted by Crunchy Data on AWS, Google Cloud or Azure",
    "Self service sign up, with published pricing",
    "Generally available. Crunchy Data is now part of Snowflake",
  ],
] as const;

export function AlternativesPage() {
  return (
    <Article
      eyebrow="Alternatives"
      title="PDS vs Aiven BYOC, PlanetScale Managed and Crunchy Bridge"
      lead={`Four ways to get MySQL or PostgreSQL run for you on a public cloud. Competitor details are from each vendor's own pages, read ${checked}; check them before you decide.`}
    >
      <ArticleSection title="At a glance">
        <DataTable
          caption="Percona Database Service compared with Aiven BYOC, PlanetScale Managed and Crunchy Bridge"
          columns={["", "Engines", "Where it runs", "How you get it", "Status"]}
          rows={rows}
        />
      </ArticleSection>

      <ArticleSection title="Aiven BYOC">
        <p>
          <a href="https://aiven.io/byoc" className={textLink}>
            Aiven BYOC
          </a>{" "}
          runs Aiven's managed services in your own AWS, Google Cloud or Azure account. Aiven
          operates them, your cloud provider bills the infrastructure, and Aiven's account team
          gives the cost estimate. Pick it for a mature, multi-cloud service with many engines. Pick
          PDS to start on your own today, on open source you can keep running if you leave.
        </p>
      </ArticleSection>

      <ArticleSection title="PlanetScale Managed">
        <p>
          <a href="https://planetscale.com/docs/plans/managed" className={textLink}>
            PlanetScale Managed
          </a>{" "}
          deploys PlanetScale's data plane into an account you own, and PlanetScale operates it. It
          comes with the{" "}
          <a href="https://planetscale.com/enterprise" className={textLink}>
            Enterprise plan
          </a>
          . Pick it for Vitess sharding at large scale with PlanetScale's team behind it. Pick PDS
          for self service MySQL and PostgreSQL without an enterprise contract.
        </p>
      </ArticleSection>

      <ArticleSection title="Crunchy Bridge">
        <p>
          <a href="https://www.crunchydata.com/products/crunchy-bridge" className={textLink}>
            Crunchy Bridge
          </a>{" "}
          is a fully managed PostgreSQL service that Crunchy Data hosts on AWS, Google Cloud or
          Azure. Crunchy Data{" "}
          <a
            href="https://www.crunchydata.com/blog/crunchy-data-joins-snowflake"
            className={textLink}
          >
            joined Snowflake
          </a>
          . Pick it for hosted PostgreSQL that is production ready today. Pick PDS when the database
          has to stay in your own AWS account, or when you also need MySQL.
        </p>
      </ArticleSection>

      <ArticleSection title="Where PDS is the weaker choice">
        <p>
          PDS is in alpha, has no backward compatibility yet, runs only on Amazon EKS, and offers
          community support until the plan operated by Percona arrives. For production data today,
          the services above are further along. For how PDS sits next to AWS's own service, see{" "}
          <a href="/pds-vs-amazon-rds/" className={textLink}>
            PDS vs Amazon RDS
          </a>
          , and for what running in your account means, see{" "}
          <a href="/byoc/" className={textLink}>
            bring your own cloud
          </a>
          .
        </p>
      </ArticleSection>
    </Article>
  );
}
