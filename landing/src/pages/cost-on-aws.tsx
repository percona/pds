import { Article, ArticleSection, DataTable } from "@/components/article";
import { textLink } from "@/lib/utils";
import { awsPrices, awsPricesGeneratedOn } from "../../../apps/ui/src/lib/aws-prices";

// The prices are the generated file the console reads too, so the two cannot
// disagree. They are on-demand, us-east-1. A month is 730 hours.
const prices = awsPrices["us-east-1"];
const hoursPerMonth = 730;
const nodeCount = 4;
const nodeVolumeGb = 80;
const exampleVolumeGb = 100;

const nodeHour = prices.nodeHour["t3.2xlarge"];
if (nodeHour === undefined) {
  throw new Error("The AWS price file has no t3.2xlarge price for us-east-1");
}

const dollars = (amount: number, digits = 2) =>
  `$${amount.toLocaleString("en-US", { minimumFractionDigits: digits, maximumFractionDigits: digits })}`;

// A rate keeps the digits AWS prices it with, and at least two.
const rate = (amount: number) =>
  `$${amount.toFixed(Math.max(2, (String(amount).split(".")[1] ?? "").length))}`;

const month = (hourly: number, count = 1) => dollars(hourly * count * hoursPerMonth);

const nodeVolumesMonthly = nodeCount * nodeVolumeGb * prices.gp3GbMonth;

// A managed environment, the one the console's Create an environment flow
// builds. The table prices the default size, three m6i.xlarge nodes, which a
// create builds when it names no size. The template sets no disk size, so each
// node gets the EKS default of 20 GB of gp3.
const managedNodeCount = 3;
const managedNodeVolumeGb = 20;
const managedNodeHour = prices.nodeHour["m6i.xlarge"];
if (managedNodeHour === undefined) {
  throw new Error("The AWS price file has no m6i.xlarge price for us-east-1");
}

// A new managed environment starts on Kubernetes 1.33, which has been in EKS
// extended support since July 29, 2026. Extended support adds $0.50 per EKS cluster
// hour on top of the standard rate, checked on the AWS pricing pages on
// December 28, 2026. The price file holds the standard rate only.
const eksExtendedSupportHour = 0.5;
const managedControlPlaneHour = prices.eksControlPlaneHour + eksExtendedSupportHour;
const baseMonthly =
  (prices.eksControlPlaneHour +
    nodeHour * nodeCount +
    prices.natGatewayHour +
    prices.publicIpv4Hour) *
    hoursPerMonth +
  nodeVolumesMonthly;

const baseRows = [
  [
    "EKS control plane",
    `${rate(prices.eksControlPlaneHour)} an hour`,
    "1",
    month(prices.eksControlPlaneHour),
  ],
  [
    "t3.2xlarge nodes (8 vCPU, 32 GiB)",
    `${rate(nodeHour)} an hour each`,
    String(nodeCount),
    month(nodeHour, nodeCount),
  ],
  [
    "NAT gateway",
    `${rate(prices.natGatewayHour)} an hour, plus $0.045 per GB through it`,
    "1",
    `${month(prices.natGatewayHour)} before traffic`,
  ],
  [
    "Public IPv4 address for the NAT gateway",
    `${rate(prices.publicIpv4Hour)} an hour`,
    "1",
    month(prices.publicIpv4Hour),
  ],
  [
    "Node volumes (gp3)",
    `${rate(prices.gp3GbMonth)} per GB a month`,
    `${nodeCount} × ${nodeVolumeGb} GB`,
    dollars(nodeVolumesMonthly),
  ],
  [
    "S3 bucket for backups",
    `${rate(prices.s3StandardGbMonth)} per GB a month`,
    "1",
    "Grows with your backups",
  ],
] as const;

const managedNodeVolumesMonthly = managedNodeCount * managedNodeVolumeGb * prices.gp3GbMonth;
const managedMonthly =
  (managedControlPlaneHour +
    managedNodeHour * managedNodeCount +
    prices.natGatewayHour +
    prices.publicIpv4Hour) *
    hoursPerMonth +
  managedNodeVolumesMonthly;

const managedRows = [
  [
    "EKS control plane (Kubernetes 1.33, extended support)",
    `${rate(managedControlPlaneHour)} an hour`,
    "1",
    month(managedControlPlaneHour),
  ],
  [
    "m6i.xlarge nodes (4 vCPU, 16 GiB)",
    `${rate(managedNodeHour)} an hour each`,
    String(managedNodeCount),
    month(managedNodeHour, managedNodeCount),
  ],
  [
    "NAT gateway",
    `${rate(prices.natGatewayHour)} an hour, plus $0.045 per GB through it`,
    "1",
    `${month(prices.natGatewayHour)} before traffic`,
  ],
  [
    "Public IPv4 address for the NAT gateway",
    `${rate(prices.publicIpv4Hour)} an hour`,
    "1",
    month(prices.publicIpv4Hour),
  ],
  [
    "Node volumes (gp3)",
    `${rate(prices.gp3GbMonth)} per GB a month`,
    `${managedNodeCount} × ${managedNodeVolumeGb} GB`,
    dollars(managedNodeVolumesMonthly),
  ],
  [
    "S3 bucket for backups",
    `${rate(prices.s3StandardGbMonth)} per GB a month`,
    "1",
    "Grows with your backups",
  ],
] as const;

const perDatabaseRows = [
  [
    "Load balancer",
    `${rate(prices.loadBalancerHour)} an hour, plus $0.008 per GB through it`,
    `${month(prices.loadBalancerHour)} before traffic`,
  ],
  [
    "Public IPv4 addresses of a public load balancer",
    `${rate(prices.publicIpv4Hour)} an hour each, one for each zone it spans`,
    `${month(prices.publicIpv4Hour, 2)} for two zones`,
  ],
  [
    "Storage for each member (gp3)",
    `${rate(prices.gp3GbMonth)} per GB a month`,
    `${dollars(exampleVolumeGb * prices.gp3GbMonth)} for ${exampleVolumeGb} GB`,
  ],
  [
    "Backups in S3",
    `${rate(prices.s3StandardGbMonth)} per GB a month`,
    `${dollars(exampleVolumeGb * prices.s3StandardGbMonth)} for ${exampleVolumeGb} GB`,
  ],
] as const;

export function CostOnAwsPage() {
  return (
    <Article
      eyebrow="Cost on AWS"
      title="What Percona Database Service costs on AWS"
      lead={
        <>
          PDS itself is $0 on the Yourself plan. What you pay is the AWS bill for the resources an
          environment creates in your own account. There are two ways to get one: a managed
          environment, which PDS builds from the console, and the setup command, which creates an
          EKS cluster or joins one you run. In us-east-1, a managed environment of the default size
          is about {dollars(Math.round(managedMonthly / 100) * 100, 0)} a month before your first
          database, and the setup command with its defaults is about{" "}
          {dollars(Math.round(baseMonthly / 100) * 100, 0)} a month, at on-demand prices checked{" "}
          {awsPricesGeneratedOn}.
        </>
      }
    >
      <ArticleSection title="What a managed environment creates">
        <p>
          In the console, Create an environment builds a managed environment in your AWS account: a
          dedicated VPC with two public and two private subnets, one NAT gateway with an Elastic IP
          address, an EKS cluster on Kubernetes 1.33 with a private endpoint, a node group, the EBS
          CSI driver, and an S3 bucket for backups with the IAM user the backups write as. You
          choose the size: Small (three m6i.large nodes), Medium (three m6i.xlarge nodes), Large
          (three m6i.2xlarge nodes), or Custom, with a node count from 3 to 12. A create that names
          no size builds three m6i.xlarge nodes, and the table prices that size. Nodes are on demand
          unless you choose Spot nodes, which cost less.
        </p>
        <DataTable
          caption="Monthly cost of a managed environment of the default size, us-east-1, on demand"
          columns={["Resource", "AWS price", "How many", "A month"]}
          rows={managedRows}
        />
        <p>
          <strong>Total before databases: about {dollars(managedMonthly, 0)} a month</strong>, plus
          NAT gateway traffic and backup storage. Kubernetes 1.33 has been in Amazon EKS extended
          support since July 29, 2026, which adds $0.50 per EKS cluster hour to the standard $0.10,
          so the control plane row uses {rate(managedControlPlaneHour)} an hour. An upgrade run
          moves the environment up one minor version at a time, and the control plane returns to the
          standard rate once it runs a version in standard support. The extended support rate was
          checked on December 28, 2026.
        </p>
      </ArticleSection>

      <ArticleSection title="What the command creates">
        <p>
          The command creates an EKS cluster with four t3.2xlarge nodes, so a Dev, a Staging and a
          Prod database fit together. It adds a NAT gateway so the nodes stay on private subnets, an
          S3 bucket for backups, an IAM user for those backups and the role the EBS driver needs.
          What it creates carries the tag <code className="font-mono">percona.com/pds</code> with
          your environment name. Activate that tag as a cost allocation tag in AWS Billing to see
          the environment on its own in Cost Explorer.
        </p>
        <DataTable
          caption="Monthly cost of an environment before any database, us-east-1, on demand"
          columns={["Resource", "AWS price", "How many", "A month"]}
          rows={baseRows}
        />
        <p>
          <strong>Total before databases: about {dollars(baseMonthly, 0)} a month</strong>, plus NAT
          gateway traffic and backup storage. Other regions cost a little more or less. The{" "}
          <a href="https://aws.amazon.com/ec2/pricing/on-demand/" className={textLink}>
            EC2
          </a>
          ,{" "}
          <a href="https://aws.amazon.com/eks/pricing/" className={textLink}>
            EKS
          </a>
          ,{" "}
          <a href="https://aws.amazon.com/vpc/pricing/" className={textLink}>
            VPC
          </a>
          ,{" "}
          <a href="https://aws.amazon.com/ebs/pricing/" className={textLink}>
            EBS
          </a>{" "}
          and{" "}
          <a href="https://aws.amazon.com/s3/pricing/" className={textLink}>
            S3
          </a>{" "}
          pricing pages have the rate for your region.
        </p>
      </ArticleSection>

      <ArticleSection title="What each database adds">
        <p>
          Each database gets its own load balancer, a volume for each member, and backups in the
          bucket. A three member database has three volumes.
        </p>
        <DataTable
          caption="Monthly cost each database adds, us-east-1, on demand"
          columns={["Resource", "AWS price", "Example"]}
          rows={perDatabaseRows}
        />
      </ArticleSection>

      <ArticleSection title="How to bring it down">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <strong>Pick a smaller managed environment.</strong> Small is three m6i.large nodes, and
            it fits fewer databases than the default size.
          </li>
          <li>
            <strong>Run without the NAT gateway.</strong> Pass{" "}
            <code className="font-mono">--public-nodes</code> to put the nodes on public subnets. It
            saves the NAT gateway and its address, and each node gets a public IPv4 address at the
            same hourly rate instead.
          </li>
          <li>
            <strong>Use fewer or smaller nodes.</strong> The command reads{" "}
            <code className="font-mono">NODES</code> and{" "}
            <code className="font-mono">NODE_TYPE</code> from the environment. Fewer nodes fit fewer
            databases, and a Staging or Prod database needs room for each member.
          </li>
          <li>
            <strong>Use your AWS discounts.</strong> The nodes are ordinary EC2 instances in your
            account, so Savings Plans, Reserved Instances and any discount you have with AWS apply.
          </li>
          <li>
            <strong>See the plan first.</strong> <code className="font-mono">--dry-run</code> prints
            what a run would create and creates nothing.
          </li>
          <li>
            <strong>Delete what you no longer use.</strong>{" "}
            <code className="font-mono">--delete --name NAME --region REGION</code> removes the EKS
            cluster, the bucket and the roles the command created, found by their tag.
          </li>
        </ul>
      </ArticleSection>

      <ArticleSection title="Compared with a managed database">
        <p>
          The environment is a fixed cost that many databases share, while a managed database
          service bills each database on its own. For one small database, a managed service is
          usually cheaper. The comparison with{" "}
          <a href="/pds-vs-amazon-rds/" className={textLink}>
            Amazon RDS
          </a>{" "}
          goes through where each one fits.
        </p>
      </ArticleSection>
    </Article>
  );
}
