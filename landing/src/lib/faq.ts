/**
 * The FAQ the home page shows. The FAQPage structured data is built from this
 * same list, so search engines read exactly the questions a visitor sees.
 */
export const faqs = [
  {
    q: "What is Percona Database Service?",
    a: "Percona Database Service (PDS) runs MySQL, PostgreSQL and MongoDB on Amazon EKS in your own AWS account. One command creates the EKS cluster and connects it, and then you create, scale, back up and restore databases from the console or from an AI agent. It is built on the Percona Operators and OpenEverest, and it is open source.",
  },
  {
    q: "How is PDS different from OpenEverest or Percona Managed Services?",
    a: "OpenEverest is open source software you install and run on a Kubernetes cluster yourself. PDS runs it for you underneath, and adds the AWS setup, a hosted console, AI agent access and support tickets. Percona Managed Services is Percona's engineers running your databases under a services contract. PDS is self service: you make the changes, and Percona runs the control plane.",
  },
  {
    q: "Which databases does PDS run?",
    a: "MySQL, PostgreSQL and MongoDB. A MongoDB database is a replica set, reachable only from inside its Kubernetes cluster for now.",
  },
  {
    q: "What does PDS cost?",
    a: "The Yourself plan is $0 a month, with community support. AWS bills the EKS cluster, its nodes, storage and load balancers to your own account. A plan operated by Percona is coming soon.",
  },
  {
    q: "Where does my data live?",
    a: "On the EKS cluster the command creates in your own AWS account. PDS does not hold the database. Backups go to an S3 bucket in that account. A support ticket has connection strings, passwords and secrets removed before it is sent.",
  },
  {
    q: "What does PDS create in my AWS account?",
    a: "A managed environment, created from the console, gets a dedicated VPC with two public and two private subnets, one NAT gateway, an EKS cluster on Kubernetes 1.33 with a private endpoint, a node group of the size you choose (three m6i.xlarge nodes when a create names no size), the EBS CSI driver, and an S3 bucket for backups with the IAM user the backups write as. The setup command, by default, creates an EKS cluster with four t3.2xlarge nodes in the region you choose, a NAT gateway, an S3 bucket for backups, and the roles that go with them. AWS bills those to your account, and each database adds a load balancer.",
  },
  {
    q: "What happens if I disconnect an environment?",
    a: "PDS stops managing it. The databases keep running, and nothing the join created in AWS is deleted. The agent on the Kubernetes cluster loses its credentials, so it can no longer act for PDS. The environment page lists what to remove, and how to keep the databases running on their own.",
  },
  {
    q: "What does alpha mean for my databases?",
    a: "There is no backward compatibility yet. Things change quickly, and you may need to recreate your setup from scratch. Run development and staging workloads, not data you cannot restore.",
  },
  {
    q: "How do we sign in?",
    a: "Open Sign in and use Google or GitHub. The first sign in creates your organization. There is no invitation to wait for.",
  },
  {
    q: "How do I get help?",
    a: "Use Contact support on the database that needs it. The ticket reaches Percona's engineers in ServiceNow with your database context attached, and with connection strings, passwords and secrets removed.",
  },
] as const;
