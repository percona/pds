import { Article, ArticleSection, DataTable } from "@/components/article";
import { textLink } from "@/lib/utils";
import { githubUrl } from "@/lib/site";

const toolRows = [
  ["Read", "List databases, environments, backups, metrics, alerts, activity and support tickets"],
  ["Wait", "Wait for a database, a backup or an environment to be ready"],
  [
    "Change",
    "Create, scale and back up a database, set its backup schedule, restore it, create an environment, and open a support ticket",
  ],
  ["Delete", "Delete a database or an environment PDS created, only when you allowed deletes"],
] as const;

function Command({ children }: { children: string }) {
  return (
    <pre className="overflow-x-auto rounded-md border border-border bg-muted px-4 py-3 font-mono text-sm text-foreground">
      <code>{children}</code>
    </pre>
  );
}

export function AiAgentsPage() {
  return (
    <Article
      eyebrow="AI agents"
      title="Manage MySQL and PostgreSQL from Claude Code and Cursor"
      lead="PDS has an MCP server, so an AI agent can create, scale, back up and restore your databases on Amazon EKS. The agent signs in as you and can do only what you allow."
    >
      <ArticleSection title="Install in Claude Code">
        <p>The pds plugin adds the PDS MCP server and a skill to Claude Code:</p>
        <Command>{`claude plugin marketplace add percona/pds
claude plugin install pds@percona-pds`}</Command>
        <p>
          The plugin works in Cursor too. Its README on{" "}
          <a href={`${githubUrl}/tree/main/plugins/pds`} className={textLink}>
            GitHub
          </a>{" "}
          has the Cursor steps.
        </p>
      </ArticleSection>

      <ArticleSection title="Any other MCP client">
        <p>
          Claude Desktop, VS Code and any client that supports remote MCP servers with OAuth can add
          this address:
        </p>
        <Command>https://pds.percona.com/mcp</Command>
        <p>A client that can only run a local command can use the bridge on npm:</p>
        <Command>npx -y @gas-lab/pds-mcp@next login</Command>
      </ArticleSection>

      <ArticleSection title="What an agent can do">
        <DataTable
          caption="What the PDS MCP tools let an agent do"
          columns={["Kind", "Tools"]}
          rows={toolRows}
        />
      </ArticleSection>

      <ArticleSection title="What you allow">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <strong>There is no token to copy.</strong> The agent opens the console in a browser,
            and you sign in there.
          </li>
          <li>
            <strong>The consent page says who is asking</strong>: the app's name and the address it
            proved it controls.
          </li>
          <li>
            <strong>Read only is selected by default.</strong> Change, or change and delete, are
            offered up to what your organization allows.
          </li>
          <li>
            <strong>You can revoke an agent at any time</strong> from the AI agents page in the
            console. Its next call is refused, and the change is recorded in Activity.
          </li>
        </ul>
      </ArticleSection>

      <ArticleSection title="Where the databases run">
        <p>
          The databases the agent creates run on an EKS cluster in your own AWS account. See{" "}
          <a href="/byoc/" className={textLink}>
            bring your own cloud
          </a>{" "}
          for what runs where.
        </p>
      </ArticleSection>
    </Article>
  );
}
