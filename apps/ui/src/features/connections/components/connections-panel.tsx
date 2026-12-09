import {
  Bot,
  Check,
  CircleCheck,
  CircleDashed,
  LifeBuoy,
  ShieldCheck,
  Sparkles,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { useId, useState } from "react";
import { Link } from "react-router";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { useIsAdmin, useSession } from "@/features/auth";
import { useFeature } from "@/features/flags";
import {
  useClearConnection,
  useSaveAssistant,
  useSaveCursor,
  useSaveServiceNow,
} from "../hooks/use-connection-mutations";
import { useConnections } from "../hooks/use-connections";
import type { ConnectionKind, ConnectionsStatus } from "../types";
import { SixtaCard } from "./sixta-card";

type FieldSpec = {
  key: string;
  label: string;
  required: boolean;
  secret: boolean;
  help: string;
};

type Connector = {
  kind: ConnectionKind;
  name: string;
  icon: LucideIcon;
  /** What the key lets PDS do, for the organization named. The first one leads the dialog. */
  uses: (organization: string) => string[];
  /** What stops when the key is removed. */
  stops: string;
  fields: FieldSpec[];
};

const anthropic: Connector = {
  kind: "assistant",
  name: "Anthropic",
  icon: Sparkles,
  uses: (organization) => [
    `Chat calls Claude models for everyone in ${organization}`,
    "Usage bills to the organization's Anthropic account",
  ],
  stops: "Chat stops using it",
  fields: [
    { key: "apiKey", label: "API key", required: true, secret: true, help: "" },
    {
      key: "baseUrl",
      label: "Base URL (optional)",
      required: false,
      secret: false,
      help: "Only for a proxy or gateway. Leave empty for Anthropic's own address.",
    },
  ],
};

const cursor: Connector = {
  kind: "cursor",
  name: "Cursor",
  icon: Bot,
  uses: (organization) => [`Chat can use Cursor models for everyone in ${organization}`],
  stops: "Chat stops using it",
  fields: [{ key: "apiKey", label: "API key", required: true, secret: true, help: "" }],
};

const serviceNow: Connector = {
  kind: "servicenow",
  name: "ServiceNow",
  icon: LifeBuoy,
  uses: (organization) => [
    "Support opens tickets with Percona in ServiceNow",
    `Everyone in ${organization} follows them on the Support page`,
  ],
  stops: "Support stops opening tickets",
  fields: [{ key: "clientToken", label: "Client token", required: true, secret: true, help: "" }],
};

/**
 * The organization's keys for other services, one card each. Everyone sees
 * which are connected. Only an admin can connect, replace or disconnect one,
 * because the control plane refuses those writes from anyone else. A stored
 * value never comes back on a read, so nothing here shows one.
 */
export function ConnectionsPanel() {
  const { data, error, isPending } = useConnections();
  const admin = useIsAdmin();
  const organization = useSession().data?.organization ?? "the organization";
  // With the assistant off nothing on this control plane would use a model key.
  const assistantOn = useFeature("assistant");
  const agentsOn = useFeature("mcp");
  // The control plane leaves the Sixta state out while its flag is off. The
  // flag is checked as well, so the card never outlives the preview.
  const sixtaOn = useFeature("sixta");
  const connectors = [...(assistantOn ? [anthropic, cursor] : []), serviceNow];

  if (isPending) {
    return <ConnectionsSkeleton />;
  }
  if (error) {
    return (
      <Card className="px-5 py-6" data-testid="connections-error">
        <p className="text-sm text-muted-foreground">{error.message}</p>
      </Card>
    );
  }

  const connected = connectors.filter((connector) => data[connector.kind]?.configured).length;

  return (
    <div className="space-y-6" data-testid="connections-panel">
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {connectors.map((connector) => (
          <ConnectorCard
            key={connector.kind}
            connector={connector}
            status={data}
            admin={admin}
            organization={organization}
          />
        ))}
        {sixtaOn && data.sixta ? (
          <SixtaCard status={data.sixta} admin={admin} organization={organization} />
        ) : null}
      </div>
      <div className="flex items-start gap-3 rounded-lg border border-border bg-card px-4 py-3">
        <ShieldCheck
          className="mt-0.5 size-4 shrink-0 text-muted-foreground"
          strokeWidth={1.5}
          aria-hidden="true"
        />
        <p className="text-sm text-muted-foreground">
          <span className="font-mono">{connected}</span> of{" "}
          <span className="font-mono">{connectors.length}</span> connected. Only admins see the
          Connect and Disconnect buttons.
          {agentsOn ? (
            <>
              {" "}
              Agents you sign in from your editor need no key here: they use your PDS sign in. See{" "}
              <Link
                to="/agents"
                className="rounded-md font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
              >
                AI agents
              </Link>
              .
            </>
          ) : null}
        </p>
      </div>
    </div>
  );
}

function ConnectorCard({
  connector,
  status,
  admin,
  organization,
}: {
  connector: Connector;
  status: ConnectionsStatus;
  admin: boolean;
  organization: string;
}) {
  const headingId = useId();
  const [dialog, setDialog] = useState<"connect" | "disconnect" | null>(null);
  const on = status[connector.kind]?.configured === true;
  const Icon = connector.icon;

  return (
    <Card
      role="region"
      aria-labelledby={headingId}
      className="flex flex-col gap-4 p-5"
      data-testid={`connection-${connector.kind}`}
    >
      <div className="flex items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2">
          <Icon className="size-5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
          <h2 id={headingId} className="truncate text-sm font-semibold">
            {connector.name}
          </h2>
        </div>
        {on ? (
          <Badge variant="success">
            <CircleCheck className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
            Connected
          </Badge>
        ) : (
          <Badge variant="outline">
            <CircleDashed className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
            Not connected
          </Badge>
        )}
      </div>
      <ul className="space-y-1.5">
        {connector.uses(organization).map((use) => (
          <li key={use} className="flex items-start gap-2 text-sm text-muted-foreground">
            <Check className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
            <span>{use}</span>
          </li>
        ))}
      </ul>
      {admin ? (
        <div className="mt-auto flex flex-wrap gap-2">
          <Button type="button" variant="outline" size="sm" onClick={() => setDialog("connect")}>
            {on ? "Replace" : "Connect"}
          </Button>
          {on ? (
            <Button type="button" variant="ghost" size="sm" onClick={() => setDialog("disconnect")}>
              Disconnect
            </Button>
          ) : null}
        </div>
      ) : null}
      {admin ? (
        <>
          <ConnectDialog
            connector={connector}
            replacing={on}
            organization={organization}
            open={dialog === "connect"}
            onOpenChange={(open) => setDialog(open ? "connect" : null)}
          />
          <DisconnectDialog
            connector={connector}
            organization={organization}
            open={dialog === "disconnect"}
            onOpenChange={(open) => setDialog(open ? "disconnect" : null)}
          />
        </>
      ) : null}
    </Card>
  );
}

/** Saves through the route for this connector, with the fields it takes. */
function useSave(kind: ConnectionKind) {
  const serviceNowSave = useSaveServiceNow();
  const assistantSave = useSaveAssistant();
  const cursorSave = useSaveCursor();

  if (kind === "servicenow") {
    return {
      mutation: serviceNowSave,
      save: (values: Record<string, string>, onSuccess: () => void) =>
        serviceNowSave.mutate({ clientToken: values.clientToken }, { onSuccess }),
    };
  }
  if (kind === "assistant") {
    return {
      mutation: assistantSave,
      save: (values: Record<string, string>, onSuccess: () => void) =>
        assistantSave.mutate(
          { apiKey: values.apiKey, baseUrl: values.baseUrl || undefined },
          { onSuccess },
        ),
    };
  }

  return {
    mutation: cursorSave,
    save: (values: Record<string, string>, onSuccess: () => void) =>
      cursorSave.mutate({ apiKey: values.apiKey }, { onSuccess }),
  };
}

function ConnectDialog({
  connector,
  replacing,
  organization,
  open,
  onOpenChange,
}: {
  connector: Connector;
  replacing: boolean;
  organization: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const formId = useId();
  const [values, setValues] = useState<Record<string, string>>({});
  const { mutation, save } = useSave(connector.kind);
  const trimmed = Object.fromEntries(
    connector.fields.map((field) => [field.key, (values[field.key] ?? "").trim()]),
  );
  const complete = connector.fields.every((field) => !field.required || trimmed[field.key] !== "");

  function change(next: boolean) {
    if (!next) {
      setValues({});
      mutation.reset();
    }
    onOpenChange(next);
  }

  return (
    <Dialog open={open} onOpenChange={change}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {replacing ? "Replace" : "Connect"} {connector.name}
          </DialogTitle>
          <DialogDescription>
            {connector.uses(organization)[0]}. PDS stores it for the organization, and it never
            comes back on screen.
          </DialogDescription>
        </DialogHeader>
        <form
          className="space-y-4"
          onSubmit={(event) => {
            event.preventDefault();
            if (!complete) {
              return;
            }
            save(trimmed, () => {
              toast.success(`${connector.name} connected`);
              change(false);
            });
          }}
        >
          {connector.fields.map((field) => (
            <Field
              key={field.key}
              id={`${formId}-${field.key}`}
              label={field.label}
              help={field.help}
            >
              {(props) => (
                <Input
                  {...props}
                  className="font-mono"
                  type={field.secret ? "password" : "text"}
                  autoComplete="off"
                  spellCheck={false}
                  value={values[field.key] ?? ""}
                  onChange={(event) =>
                    setValues((current) => ({ ...current, [field.key]: event.target.value }))
                  }
                />
              )}
            </Field>
          ))}
          {mutation.error ? (
            <p role="alert" className="text-sm text-destructive">
              {mutation.error.message}
            </p>
          ) : null}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => change(false)}>
              Cancel
            </Button>
            <Button type="submit" disabled={!complete} loading={mutation.isPending}>
              {mutation.isPending ? "Saving..." : "Save"}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function DisconnectDialog({
  connector,
  organization,
  open,
  onOpenChange,
}: {
  connector: Connector;
  organization: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const clear = useClearConnection();

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent onEscapeKeyDown={(event) => event.preventDefault()}>
        <DialogHeader>
          <DialogTitle>Disconnect {connector.name}</DialogTitle>
          <DialogDescription>
            PDS forgets the {connector.name} key for everyone in {organization}. {connector.stops}{" "}
            until an admin connects it again.
          </DialogDescription>
        </DialogHeader>
        {clear.error ? (
          <p role="alert" className="text-sm text-destructive">
            {clear.error.message}
          </p>
        ) : null}
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            loading={clear.isPending}
            onClick={() =>
              clear.mutate(connector.kind, {
                onSuccess: () => {
                  toast.success(`${connector.name} disconnected`);
                  onOpenChange(false);
                },
              })
            }
          >
            {clear.isPending ? "Disconnecting..." : "Disconnect"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ConnectionsSkeleton() {
  return (
    <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3" data-testid="connections-loading">
      {[0, 1, 2].map((card) => (
        <Card key={card} className="space-y-3 p-5">
          <Skeleton className="h-4 w-24" />
          <Skeleton className="h-9 w-full" />
        </Card>
      ))}
    </div>
  );
}
