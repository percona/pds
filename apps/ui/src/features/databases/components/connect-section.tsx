import { Clock, Copy, Info, KeyRound, Terminal, TriangleAlert } from "lucide-react";
import { useId, useState, type ReactNode } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { useFeature } from "@/features/flags";
import { cn } from "@/lib/utils";
import { allowsAnyAddress, copiesHere, reachabilityOf, visibilityOf } from "../access";
import { fetchDatabaseCredential } from "../api";
import {
  cliCommand,
  connectBlockedReason,
  forwardedCliCommand,
  localForwardCommand,
  maskedConnectionUri,
  mongodbAccountNote,
  mongodbDirectNote,
  mongodbNote,
  passwordFromUri,
  portForwardCommand,
  readSecretCommand,
  useContextCommand,
} from "../connect";
import type { Database } from "../types";
import { AccessSummary } from "./access-summary";

type ConnectFrom = "laptop" | "app" | "agent";

const origins: readonly { id: ConnectFrom; label: string }[] = [
  { id: "laptop", label: "From your laptop" },
  { id: "app", label: "From your app" },
  { id: "agent", label: "From an AI agent" },
];

/**
 * The first thing on the Overview: how to reach this database, split by where
 * the connection starts. Every command here is a string to paste.
 *
 * No password is ever rendered. A block shows the mask, and the copy click
 * fetches the credential and writes the finished string to the clipboard, so a
 * screen share of this card gives nothing away.
 */
export function ConnectSection({
  database,
  local = false,
}: {
  database: Database;
  /** The environment runs on its owner's machine, whose network does not reach the load balancer. */
  local?: boolean;
}) {
  const [from, setFrom] = useState<ConnectFrom>("laptop");
  const titleId = useId();
  // An agent connects through the MCP server, so with that surface off the
  // way in it would describe is not there.
  const agentsOn = useFeature("mcp");

  return (
    <Card role="region" aria-labelledby={titleId}>
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-5 py-3">
        <h2 id={titleId} className="text-base font-semibold">
          Connect
        </h2>
        <AccessSummary
          database={database}
          local={local}
          className="text-xs text-muted-foreground"
        />
      </div>
      <div className="space-y-4 px-5 py-4">
        {database.connection ? (
          <>
            {/* A toggle rather than tabs: this sits inside the page's own tab
                panel, and a tab strip inside a tab strip reads as two levels
                of the same thing. */}
            <div
              role="group"
              aria-label="Connect from"
              className="inline-flex flex-wrap gap-1 rounded-md border border-input bg-muted p-0.5"
            >
              {origins
                .filter((origin) => origin.id !== "agent" || agentsOn)
                .map((origin) => (
                  <button
                    key={origin.id}
                    type="button"
                    aria-pressed={from === origin.id}
                    onClick={() => setFrom(origin.id)}
                    className={cn(
                      "rounded-md px-3 py-1.5 text-sm font-medium text-muted-foreground transition-colors",
                      "focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary",
                      from === origin.id && "bg-background text-foreground shadow-sm",
                    )}
                  >
                    {origin.label}
                  </button>
                ))}
            </div>
            {from === "laptop" ? <FromLaptop database={database} local={local} /> : null}
            {from === "app" ? <FromApp database={database} local={local} /> : null}
            {from === "agent" && agentsOn ? <FromAgent database={database} local={local} /> : null}
          </>
        ) : (
          <>
            <Pending database={database} />
            <p className="text-sm text-muted-foreground">{connectBlockedReason(database)}</p>
          </>
        )}
      </div>
    </Card>
  );
}

/**
 * Writes a value to the clipboard and says so. The value is produced on the
 * click, so a credential is fetched only when someone asks for it and is
 * never held in state.
 */
async function copyToClipboard(
  produce: () => Promise<string>,
  done: string,
  empty: string,
  failed: string,
): Promise<void> {
  try {
    const value = await produce();
    if (!value) {
      toast.error(empty);

      return;
    }

    await navigator.clipboard.writeText(value);
    toast.success(done);
  } catch (error) {
    if (error instanceof Error && error.name === "NotAllowedError") {
      toast.error("The browser blocked the copy. Select the text and copy it.");

      return;
    }

    // The answer says whether this database is still coming up or its
    // password is not held here.
    toast.error(error instanceof Error ? error.message : failed);
  }
}

function FromLaptop({ database, local }: { database: Database; local: boolean }) {
  if (local) {
    return <KubectlSteps database={database} local />;
  }
  if (copiesHere(database)) {
    return <PublicLaptop database={database} />;
  }

  return (
    <>
      <Pending database={database} />
      <KubectlSteps database={database} />
    </>
  );
}

/**
 * A public database's password is held by the control plane, so its string
 * can be copied here. The mask is what shows; the copy fetches the real one.
 */
function PublicLaptop({ database }: { database: Database }) {
  const ranges = database.access?.sourceRanges ?? [];
  const client = clientName(database);
  const copyCredential = (take: (uri: string) => string, done: string, empty: string) =>
    copyToClipboard(
      async () => take(await fetchDatabaseCredential(database.id)),
      done,
      empty,
      "The connection string could not be copied.",
    );

  return (
    <>
      {ranges.length === 0 || allowsAnyAddress(ranges) ? (
        <div className="flex items-start gap-3 rounded-lg border border-border bg-card px-4 py-3">
          <TriangleAlert
            className="mt-0.5 size-4 shrink-0 text-warning"
            strokeWidth={1.5}
            aria-hidden="true"
          />
          <div className="space-y-0.5">
            <p className="text-sm font-medium">Open to any address on the internet</p>
            <p className="text-sm text-muted-foreground">
              Anyone who learns the password can connect.
            </p>
          </div>
        </div>
      ) : null}
      <Block
        label="Connection string"
        value={maskedConnectionUri(database)}
        empty="The connection string cannot be shown here. Copy it to get the real one."
        copyWhenEmpty
        note={
          database.engine === "mongodb"
            ? `The password is hidden. Copy the string to get the real one. ${mongodbNote(database)}`
            : "The password is hidden. Copy the string to get the real one."
        }
        copyLabel="Copy connection string"
        onCopy={() =>
          copyCredential(
            (uri) => uri,
            "Connection string copied",
            "The connection string is not available yet. Try again in a moment.",
          )
        }
      />
      <div className="flex flex-wrap gap-2">
        <CopyButton
          variant="outline"
          icon={<KeyRound strokeWidth={1.5} aria-hidden="true" />}
          label="Copy password"
          onCopy={() =>
            copyCredential(
              passwordFromUri,
              "Password copied",
              "The password is not available yet. Try again in a moment.",
            )
          }
        />
        <CopyButton
          variant="ghost"
          icon={<Terminal strokeWidth={1.5} aria-hidden="true" />}
          label={`Copy ${client} command`}
          onCopy={() =>
            copyToClipboard(
              async () => cliCommand(database, ""),
              "Command copied",
              "The command could not be copied.",
              "The command could not be copied.",
            )
          }
        />
      </div>
      {/* The string's note above already says what the account can do. */}
      <MemberAddresses database={database} withAccountNote={false} />
      {ranges.length > 0 ? (
        <p className="text-xs text-muted-foreground">
          Accepts connections from{" "}
          <span className="break-all font-mono text-foreground">{ranges.join(", ")}</span>.
        </p>
      ) : null}
    </>
  );
}

function clientName(database: Database): string {
  if (database.engine === "postgresql") {
    return "psql";
  }
  if (database.engine === "mongodb") {
    return "mongosh";
  }

  return "mysql";
}

function CopyButton({
  variant,
  icon,
  label,
  onCopy,
}: {
  variant: "outline" | "ghost";
  icon: ReactNode;
  label: string;
  onCopy: () => Promise<void>;
}) {
  const [copying, setCopying] = useState(false);

  return (
    <Button
      variant={variant}
      size="sm"
      loading={copying}
      onClick={() => {
        setCopying(true);
        void onCopy().finally(() => setCopying(false));
      }}
    >
      {copying ? null : icon}
      {label}
    </Button>
  );
}

/**
 * The whole path to a shell prompt, in the order you run it: point kubectl at
 * the environment, print the password, forward the port when the database is
 * inside the cluster, then connect.
 *
 * A private database keeps its password on the environment, so these commands
 * are the way in. One behind a private load balancer is reached at its address
 * from the VPC, and has no Service to forward. On a local environment the port
 * is always forwarded, because on a Mac the load balancer's address exists only
 * inside Docker, and kubectl already points at the Kubernetes cluster.
 */
function KubectlSteps({ database, local = false }: { database: Database; local?: boolean }) {
  const environment = database.environment;
  const direct = !local && reachabilityOf(database) === "external";
  const steps = [
    {
      title: "Point kubectl at the Kubernetes cluster",
      value: local ? "" : useContextCommand(environment),
    },
    { title: "Read the password", value: readSecretCommand(database) },
    {
      title: "Forward the port, in its own shell",
      value: direct ? "" : local ? localForwardCommand(database) : portForwardCommand(database),
    },
    direct
      ? { title: "Connect from your VPC", value: cliCommand(database, "") }
      : { title: "Connect", value: forwardedCliCommand(database) },
  ].filter((step) => step.value !== "");
  const passwordStep = local ? 1 : 2;

  return (
    <>
      <p className="text-sm">
        {direct
          ? "Run these from your VPC, or a network connected to it."
          : "Run these in a terminal where kubectl reaches the Kubernetes cluster."}{" "}
        The password stays on the Kubernetes cluster: step {passwordStep} reads it there.
      </p>
      <ol className="space-y-4">
        {steps.map((step, index) => (
          <li key={step.title}>
            <Block
              label={`${index + 1}. ${step.title}`}
              value={step.value}
              empty=""
              copyLabel={`Copy step ${index + 1}`}
              onCopy={() =>
                copyToClipboard(
                  async () => step.value,
                  "Command copied",
                  "The command could not be copied.",
                  "The command could not be copied.",
                )
              }
            />
          </li>
        ))}
      </ol>
      <p className="text-xs text-muted-foreground">
        Step {steps.length} asks for the password from step {passwordStep}.
        {local ? null : (
          <>
            {" "}
            Your kubeconfig may call the context something other than{" "}
            <span className="font-mono">{environment}</span>.
          </>
        )}
      </p>
      {local ? null : <MemberAddresses database={database} withAccountNote />}
      {!local && visibilityOf(database) === "cluster" ? (
        <div className="flex items-start gap-3 rounded-lg border border-border bg-card px-4 py-3">
          <Info
            className="mt-0.5 size-4 shrink-0 text-muted-foreground"
            strokeWidth={1.5}
            aria-hidden="true"
          />
          <p className="text-sm text-muted-foreground">
            For a connection string you can paste, choose public access with an allow list when you
            create a database. Access is set at creation.
          </p>
        </div>
      ) : null}
    </>
  );
}

/**
 * Where an app connects. An app on the same environment uses the address
 * inside the Kubernetes cluster; one elsewhere uses the load balancer's.
 * Either way the password comes from the Secret on the environment, so it
 * stays out of code and images.
 */
function FromApp({ database, local }: { database: Database; local: boolean }) {
  const connection = database.connection;
  const reachability = reachabilityOf(database);
  if (!connection) {
    return null;
  }

  return (
    <>
      <p className="text-sm">{appReach(database, local)}</p>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-6 gap-y-2 text-sm">
        {/* A pending external database publishes its in-cluster host, which a
            client outside the cluster cannot use. */}
        {reachability === "pending" ? (
          <Detail label="Host" value="Pending" pending />
        ) : (
          <Detail label="Host" value={connection.host} />
        )}
        <Detail label="Port" value={String(connection.port)} />
        <Detail label="User" value={connection.username} />
        <dt className="text-muted-foreground">Password</dt>
        <dd>
          {connection.secretName ? (
            <>
              Secret <span className="font-mono">{connection.secretName}</span>, namespace{" "}
              <span className="font-mono">{database.namespace}</span>
            </>
          ) : (
            <>
              A Secret in namespace <span className="font-mono">{database.namespace}</span>. Step{" "}
              {local ? 1 : 2} under From your laptop names it and reads it.
            </>
          )}
        </dd>
      </dl>
      {database.engine === "mongodb" && reachability === "internal" ? (
        <div className="space-y-1.5">
          <p className="text-sm text-muted-foreground">
            Connection string for a workload on {database.environment}
          </p>
          <p className="break-all rounded-md bg-muted px-3 py-2 font-mono text-xs">
            {maskedConnectionUri(database)}
          </p>
          <p className="text-xs text-muted-foreground">
            Put the password from the Secret in place of the dots, and write characters such as @ :
            / ? # as %40 %3A %2F %3F %23. {mongodbAccountNote}
          </p>
        </div>
      ) : null}
      <MemberAddresses database={database} withAccountNote />
      <p className="text-xs text-muted-foreground">
        A Secret is read only in its own namespace. For an app in another namespace, copy the Secret
        there or use your secret manager.
      </p>
    </>
  );
}

function appReach(database: Database, local: boolean): string {
  const reachability = reachabilityOf(database);
  if (reachability === "internal") {
    return "An app running on the same Kubernetes cluster connects to the in-cluster address and reads the password from the Secret, so nothing secret goes into your code or your image.";
  }
  if (reachability === "pending") {
    return `The host appears once the load balancer has an address. Until then, only an app on ${database.environment} can connect.`;
  }
  if (local) {
    return "An app on the same Kubernetes cluster, or in a container on its Docker network, connects at this address and reads the password from the Secret, so nothing secret goes into your code or your image.";
  }
  if (visibilityOf(database) === "private") {
    return "An app in your VPC, or a network connected to it, connects at this address and reads the password from the Secret, so nothing secret goes into your code or your image.";
  }

  return "An app connects at this address from any network the allow list accepts, and reads the password from the Secret, so nothing secret goes into your code or your image.";
}

/**
 * An agent connects from the developer's computer with a password the control
 * plane hands over, which only a public database's is. Any other database
 * says so rather than suggesting a prompt that cannot work.
 */
function FromAgent({ database, local }: { database: Database; local: boolean }) {
  if (local || !copiesHere(database)) {
    return (
      <p className="text-sm text-muted-foreground">
        An AI agent connects from your computer with a password the control plane hands over. The
        password for <span className="font-mono text-foreground">{database.name}</span> stays on the
        Kubernetes cluster it runs on, so connect with the steps under From your laptop.
      </p>
    );
  }

  return (
    <>
      <div className="space-y-1.5">
        <p className="text-sm">With the pds plugin in Claude Code or Cursor, ask:</p>
        <p className="rounded-md bg-muted px-3 py-2 font-mono text-xs whitespace-pre-wrap">
          Connect to {database.name} on {database.environment} and show the ten slowest queries from
          the last hour.
        </p>
      </div>
      <p className="text-sm text-muted-foreground">
        The plugin&apos;s local data server opens the connection on your computer and runs read only
        queries unless you allow more.
      </p>
      <Button variant="outline" size="sm" asChild>
        <Link to="/agents">Set up an agent</Link>
      </Button>
    </>
  );
}

/**
 * Every member of a MongoDB database behind its own load balancer, and why a
 * string from outside reaches only the first. A client that needs the primary
 * swaps the address in itself, so each one is shown in full. Nothing for any
 * other database.
 */
function MemberAddresses({
  database,
  withAccountNote,
}: {
  database: Database;
  withAccountNote: boolean;
}) {
  const members = database.connection?.members ?? [];
  if (database.engine !== "mongodb" || reachabilityOf(database) !== "external") {
    return null;
  }

  return (
    <div className="space-y-1.5">
      <p className="text-xs text-muted-foreground">{mongodbDirectNote}</p>
      <ul className="space-y-1">
        {members.map((member) => (
          <li key={member} className="break-all font-mono text-xs">
            {member}
          </li>
        ))}
      </ul>
      {withAccountNote ? (
        <p className="text-xs text-muted-foreground">{mongodbNote(database)}</p>
      ) : null}
    </div>
  );
}

type BlockProps = {
  label: string;
  value: string;
  /** Said in place of the string when there is none to show. */
  empty: string;
  /**
   * Whether a copy still works with nothing on screen. True where the string
   * is fetched rather than shown, so a mask this could not build says nothing
   * about whether the real one can be had.
   */
  copyWhenEmpty?: boolean;
  note?: string;
  copyLabel: string;
  onCopy: () => Promise<void>;
};

/** One thing to paste: what it is, the string itself, and a copy for it. */
function Block({ label, value, empty, copyWhenEmpty, note, copyLabel, onCopy }: BlockProps) {
  const [copying, setCopying] = useState(false);

  async function run(): Promise<void> {
    setCopying(true);
    try {
      await onCopy();
    } finally {
      setCopying(false);
    }
  }

  const copy = (
    <Button variant="outline" loading={copying} aria-label={copyLabel} onClick={() => void run()}>
      {copying ? null : <Copy strokeWidth={1.5} aria-hidden="true" />}
      Copy
    </Button>
  );

  // An empty mono box says nothing. The sentence says which of the two
  // reasons it is, and a copy that can only fail is not offered.
  if (!value) {
    return (
      <div className="space-y-1.5">
        <p className="text-sm text-muted-foreground">{label}</p>
        <p className="text-sm">{empty}</p>
        {note ? <p className="text-xs text-muted-foreground">{note}</p> : null}
        {copyWhenEmpty ? copy : null}
      </div>
    );
  }

  return (
    <div className="space-y-1.5">
      <p className="text-sm text-muted-foreground">{label}</p>
      <p className="break-all rounded-md bg-muted px-3 py-2 font-mono text-xs">{value}</p>
      {note ? <p className="text-xs text-muted-foreground">{note}</p> : null}
      {copy}
    </div>
  );
}

type DetailProps = {
  label: string;
  value: string;
  /** A placeholder rather than a value, so it is not set in mono. */
  pending?: boolean;
};

function Detail({ label, value, pending }: DetailProps) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className={pending ? "text-muted-foreground" : "break-all font-mono"}>{value}</dd>
    </>
  );
}

/**
 * A database behind a load balancer that has no address yet. The address is
 * what a client outside the Kubernetes cluster needs, so until it exists the
 * way in is from inside.
 */
function Pending({ database }: { database: Database }) {
  if (reachabilityOf(database) !== "pending") {
    return null;
  }

  return (
    <div className="space-y-1">
      <p className="flex items-center gap-2 text-sm">
        <Clock
          className="size-4 shrink-0 text-muted-foreground"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        {visibilityOf(database) === "private"
          ? "Private address pending"
          : "Public address pending"}
      </p>
      <p className="text-sm text-muted-foreground">
        The host appears here once the load balancer has an address. Until then, connect from inside
        the Kubernetes cluster.
      </p>
    </div>
  );
}
