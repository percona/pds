import { Article, ArticleSection, DataTable } from "@/components/article";
import { textLink } from "@/lib/utils";

const rows = [
  ["Databases, their data and volumes", "Your AWS account", "Never"],
  ["Backups", "An S3 bucket in your account", "Never"],
  ["Nodes, network and load balancers", "Your AWS account, under your IAM and tags", "Never"],
  [
    "The agent that applies changes",
    "Your EKS cluster",
    "Reports status and health to the control plane",
  ],
  [
    "Console, sign in, AI agent access and activity",
    "The PDS control plane, run by Percona",
    "Holds names, sizes and status, not your data",
  ],
  [
    "Support tickets",
    "Percona's engineers, in ServiceNow",
    "With connection strings, passwords and secrets removed",
  ],
] as const;

export function ByocPage() {
  return (
    <Article
      eyebrow="Bring your own cloud"
      title="Bring your own cloud MySQL and PostgreSQL"
      lead="Bring your own cloud (BYOC) means the database runs in your cloud account while someone else gives you the tools to run it. With PDS, MySQL and PostgreSQL run on Amazon EKS in your AWS account, and you manage them from a console Percona hosts."
    >
      <ArticleSection title="What runs where">
        <DataTable
          caption="Where each part of PDS runs"
          columns={["Part", "Where it runs", "What leaves your account"]}
          rows={rows}
        />
        <p>
          The agent on your EKS cluster calls out to the control plane, so nothing in your account
          has to accept connections from Percona.
        </p>
      </ArticleSection>

      <ArticleSection title="Why run databases in your own account">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <strong>Your data stays put.</strong> It sits in the region and account you choose,
            under the security tools you already use.
          </li>
          <li>
            <strong>Your AWS terms apply.</strong> The nodes are your EC2 instances, so Savings
            Plans and discounts with AWS count toward them.
          </li>
          <li>
            <strong>You can see everything.</strong> Every node, volume and load balancer is in your
            account and tagged with the environment name.
          </li>
        </ul>
      </ArticleSection>

      <ArticleSection title="What happens when you leave">
        <p>
          Disconnect the environment in the console and PDS stops managing it. The databases keep
          running, and nothing the setup created in AWS is deleted. The agent loses its credentials,
          so it can no longer act for PDS. The environment page lists what to remove, and how to
          keep the databases running on their own on open source: the Percona Operators and
          OpenEverest.
        </p>
      </ArticleSection>

      <ArticleSection title="How PDS differs from other BYOC services">
        <p>
          Many BYOC database services come with an enterprise plan or a quote from sales. PDS is
          self service and open source: one command creates the environment, and the Yourself plan
          is $0. It is also in alpha, so it is for development and staging data for now. The{" "}
          <a href="/alternatives/" className={textLink}>
            alternatives
          </a>{" "}
          page compares it with Aiven BYOC, PlanetScale Managed and Crunchy Bridge, and{" "}
          <a href="/cost-on-aws/" className={textLink}>
            cost on AWS
          </a>{" "}
          lists what AWS bills you.
        </p>
      </ArticleSection>
    </Article>
  );
}
