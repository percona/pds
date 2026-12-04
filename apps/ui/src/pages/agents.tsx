import { ChevronRight, ShieldCheck } from "lucide-react";
import { useId, useState, type ReactNode } from "react";
import { Link } from "react-router";
import { PageHeader } from "@/components/layout/page-header";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { ConnectedAgents } from "@/features/agent-sessions";
import { useIsAdmin, useSession } from "@/features/auth";
import { engineListPhrase } from "@/features/databases";
import {
  accessChoices,
  bridgeConfig,
  claudeCodeInstall,
  claudeCodeStart,
  claudeCodeUpdate,
  defaultOrigin,
  loginCommand,
  mcpAddress,
  type Access,
} from "@/features/agents";
import { CommandBlock } from "@/features/environments";
import { useAiSettings, type AiAccess } from "@/features/organization-ai";
import { cn } from "@/lib/utils";

const intro =
  "Work with PDS from Claude Code, Cursor or any MCP client. An agent signs in as you, does only what you allow, and what it does is recorded as yours.";

const allows: Record<AiAccess, string> = {
  read: "lets agents read databases. Changing and deleting stay with people.",
  change: "lets agents read and change databases. Deleting stays with people.",
  change_delete: "lets agents read, change and delete databases.",
};

/** The organization's ceiling on every agent, as one sentence. An admin can follow it to change it. */
function OrganizationAllows() {
  const { data } = useAiSettings();
  const organization = useSession().data?.organization ?? "Your organization";
  const admin = useIsAdmin();
  const sentence = data ? allows[data.access] : undefined;
  if (!sentence) {
    return null;
  }

  return (
    <div
      role="note"
      className="flex items-start gap-3 rounded-lg border border-border bg-card px-4 py-3"
    >
      <ShieldCheck
        className="mt-0.5 size-4 shrink-0 text-muted-foreground"
        strokeWidth={1.5}
        aria-hidden="true"
      />
      <p className="text-sm text-muted-foreground">
        {organization} {sentence} An admin sets this in{" "}
        {admin ? (
          <Link to="/settings" className="font-medium text-primary underline">
            Organization settings
          </Link>
        ) : (
          "Organization settings"
        )}
        .
      </p>
    </div>
  );
}

const defaultHost = new URL(defaultOrigin).host;

function Address({ origin }: { origin: string }) {
  return <CommandBlock command={mcpAddress(origin)} label="Copy address" copied="Address copied" />;
}

/** A card with its own heading, so each way in is a region a reader can find by name. */
function WayIn({
  title,
  subtitle,
  badge,
  level = 3,
  children,
}: {
  title: string;
  subtitle: string;
  badge?: string;
  level?: 2 | 3;
  children: ReactNode;
}) {
  const titleId = useId();
  const Heading = level === 2 ? "h2" : "h3";

  return (
    <Card role="region" aria-labelledby={titleId} className="min-w-0 space-y-3 p-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 space-y-1">
          <Heading id={titleId} className="text-base font-semibold">
            {title}
          </Heading>
          <p className="text-xs text-muted-foreground">{subtitle}</p>
        </div>
        {badge ? <Badge variant="outline">{badge}</Badge> : null}
      </div>
      {children}
    </Card>
  );
}

function More({ summary, children }: { summary: string; children: ReactNode }) {
  return (
    <details className="group border-t border-border pt-3">
      <summary className="flex cursor-pointer list-none items-center gap-1.5 rounded-md text-sm font-medium focus-visible:outline-2 focus-visible:outline-primary [&::-webkit-details-marker]:hidden">
        <ChevronRight
          className="size-4 shrink-0 group-open:rotate-90"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        {summary}
      </summary>
      <div className="mt-3 space-y-3">{children}</div>
    </details>
  );
}

export function AgentsPage() {
  const [access, setAccess] = useState<Access>("read");
  const origin = window.location.origin;
  const selfHosted = origin !== defaultOrigin;
  const pluginsId = useId();

  return (
    <div className="max-w-4xl animate-fade-in space-y-6">
      <PageHeader title="AI agents" description={intro} />
      <OrganizationAllows />

      <section aria-labelledby={pluginsId} className="space-y-3">
        <h2 id={pluginsId} className="text-base font-semibold">
          Plugins
        </h2>
        <div className="grid gap-4 md:grid-cols-2">
          <WayIn
            title="Claude Code"
            subtitle={`The pds plugin, with a local data server for ${engineListPhrase}`}
            badge="Recommended"
          >
            <p className="text-sm">Run this in a terminal:</p>
            <CommandBlock
              command={claudeCodeInstall}
              label="Copy install commands"
              copied="Install commands copied"
            />
            {selfHosted ? (
              <>
                <p className="text-sm">
                  The plugin signs in to <span className="font-mono">{defaultHost}</span> unless you
                  start Claude Code with this control plane&apos;s address.
                </p>
                <CommandBlock
                  command={claudeCodeStart(origin)}
                  label="Copy start command"
                  copied="Start command copied"
                />
              </>
            ) : null}
            <p className="text-sm text-muted-foreground">
              Then open /mcp in Claude Code, choose plugin:pds:pds and sign in in your browser.
              {selfHosted ? null : (
                <>
                  {" "}
                  The plugin already points at <span className="font-mono">{defaultHost}</span>, so
                  there is no address to set.
                </>
              )}
            </p>
            <More summary="Update the plugin">
              <CommandBlock
                command={claudeCodeUpdate}
                label="Copy update commands"
                copied="Update commands copied"
              />
              <p className="text-xs text-muted-foreground">Restart Claude Code after the update.</p>
            </More>
          </WayIn>

          <WayIn title="Cursor" subtitle="The same pds plugin, from the Cursor marketplace">
            <ol className="list-decimal space-y-1.5 pl-5 text-sm">
              <li>In Cursor, open Customize.</li>
              <li>
                Add the marketplace <span className="font-mono">percona-pds</span> from the
                repository <span className="font-mono">percona/pds</span>.
              </li>
              <li>
                Install <span className="font-mono">pds</span> and sign in in your browser.
                {selfHosted ? null : (
                  <>
                    {" "}
                    It already points at <span className="font-mono">{defaultHost}</span>.
                  </>
                )}
              </li>
            </ol>
            {selfHosted ? (
              <>
                <p className="text-sm">
                  The plugin points at <span className="font-mono">{defaultHost}</span>. Add this
                  control plane as a remote MCP server by hand with this address, and sign in in
                  your browser.
                </p>
                <Address origin={origin} />
              </>
            ) : null}
          </WayIn>
        </div>
      </section>

      <WayIn
        level={2}
        title="Any MCP client"
        subtitle="Claude Desktop, VS Code and other clients that support remote servers"
      >
        <p className="text-sm">
          Add this address as a remote MCP server. Your client opens the browser to sign in. Check
          what the agent may do, then allow it.
        </p>
        <Address origin={origin} />
        <More summary="My client only runs a local command">
          <p className="text-sm">Choose what the agent may do, then run this once to sign in.</p>
          <div
            role="radiogroup"
            aria-label="What the agent may do"
            className="grid gap-2 sm:grid-cols-3"
          >
            {accessChoices.map((choice) => {
              const selected = access === choice.id;

              return (
                <label
                  key={choice.id}
                  className={cn(
                    "flex cursor-pointer items-start gap-2 rounded-lg border p-3 text-sm",
                    "has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-primary",
                    selected ? "border-primary bg-accent" : "border-border",
                  )}
                >
                  <input
                    type="radio"
                    name="agent-access"
                    value={choice.id}
                    checked={selected}
                    onChange={() => setAccess(choice.id)}
                    className="mt-0.5 accent-primary"
                  />
                  <span className="space-y-0.5">
                    <span className="block font-medium">{choice.title}</span>
                    <span className="block text-xs text-muted-foreground">{choice.hint}</span>
                  </span>
                </label>
              );
            })}
          </div>
          <CommandBlock
            command={loginCommand(origin, access)}
            label="Copy sign in command"
            copied="Sign in command copied"
          />
          <p className="text-sm text-muted-foreground">
            It opens your browser. Allow access and the agent works as you. Run it again if the sign
            in expires or you want to allow more.
          </p>
          <p className="text-sm">
            Then add this to your client&apos;s MCP settings and restart it.
          </p>
          <CommandBlock command={bridgeConfig(origin)} label="Copy config" copied="Config copied" />
          <p className="text-sm text-muted-foreground">
            Ask the agent to list your databases. If the tools are missing, read the reason in your
            client&apos;s MCP server log. The bridge follows the next release. To stay on one build,
            replace next with a version number.
          </p>
        </More>
      </WayIn>

      <ConnectedAgents />
    </div>
  );
}
