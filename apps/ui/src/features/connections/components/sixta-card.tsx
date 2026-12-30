import {
  Check,
  CircleCheck,
  CircleDashed,
  CircleOff,
  CirclePause,
  Clock,
  ExternalLink,
  FlaskConical,
  Stethoscope,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { useId, useState } from "react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import type { BadgeProps } from "@/components/ui/badge";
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
import { InlineError } from "@/components/ui/inline-error";
import { Input } from "@/components/ui/input";
import { formatDate } from "@/lib/format";
import { safeLink } from "@/lib/safe-link";
import {
  useDisconnectSixta,
  useSaveSixtaToken,
  useSixtaAction,
} from "../hooks/use-sixta-mutations";
import type { SixtaAllowance, SixtaState, SixtaStatus } from "../types";

/** Where a self-hosted admin gets a token. */
const sixtaUrl = "https://sixta.ai";

const uses = [
  "Reads your PostgreSQL and MySQL databases when they are created, scaled or restored, once a day, and when an alert starts firing",
  "Shows what it noticed on each database page",
];

/** What leaves the environment, said on Enable and kept on the card. */
function dataStatement(organization: string): string {
  return `Sixta receives named settings, table statistics, normalised query shapes, table and index definitions and metrics of your PostgreSQL and MySQL databases, as a processor for ${organization}. No row data, statement values or credentials leave your environment.`;
}

const stateBadges: Record<
  SixtaState,
  { label: string; icon: LucideIcon; variant: BadgeProps["variant"] }
> = {
  not_connected: { label: "Not connected", icon: CircleDashed, variant: "outline" },
  enabled: { label: "Enabled", icon: CircleCheck, variant: "success" },
  paused: { label: "Paused", icon: CirclePause, variant: "muted" },
  disabled: { label: "Disabled", icon: CircleOff, variant: "outline" },
};

/**
 * The Sixta card. Everyone sees the state and the allowance. Only an admin
 * gets the controls, because the control plane refuses those writes from
 * anyone else. A token is typed once, sent once and never shown again.
 */
export function SixtaCard({
  status,
  admin,
  organization,
}: {
  status: SixtaStatus;
  admin: boolean;
  organization: string;
}) {
  const headingId = useId();
  const [dialog, setDialog] = useState<"enable" | "disable" | "disconnect" | null>(null);
  const toggle = useSixtaAction();
  const badge = stateBadges[status.state];
  const paste = status.mode === "paste";
  const connected = status.state === "enabled" || status.state === "paused";
  const asksForToken = paste && (status.state === "not_connected" || status.state === "disabled");

  return (
    <Card
      role="region"
      aria-labelledby={headingId}
      className="flex flex-col gap-4 p-5"
      data-testid="connection-sixta"
    >
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <Stethoscope className="size-5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
          <h2 id={headingId} className="truncate text-sm font-semibold">
            Sixta
          </h2>
          <Badge variant="muted">
            <FlaskConical className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
            Technical preview
          </Badge>
        </div>
        <Badge variant={badge.variant}>
          <badge.icon className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
          {badge.label}
        </Badge>
      </div>
      <ul className="space-y-1.5">
        {uses.map((use) => (
          <li key={use} className="flex items-start gap-2 text-sm text-muted-foreground">
            <Check className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
            <span>{use}</span>
          </li>
        ))}
      </ul>
      <p className="text-sm text-muted-foreground">{dataStatement(organization)}</p>
      <StateNote status={status} />
      {connected && status.allowance ? <Meter allowance={status.allowance} /> : null}
      {admin && asksForToken ? <TokenForm /> : null}
      {admin ? (
        <div className="mt-auto flex flex-wrap gap-2">
          {!paste && (status.state === "not_connected" || status.state === "disabled") ? (
            <Button type="button" variant="outline" size="sm" onClick={() => setDialog("enable")}>
              Enable
            </Button>
          ) : null}
          {!paste && status.state === "enabled" ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              loading={toggle.isPending}
              onClick={() =>
                toggle.mutate("pause", { onSuccess: () => toast.success("Sixta paused") })
              }
            >
              Pause
            </Button>
          ) : null}
          {!paste && status.state === "paused" ? (
            <Button
              type="button"
              variant="outline"
              size="sm"
              loading={toggle.isPending}
              onClick={() =>
                toggle.mutate("resume", { onSuccess: () => toast.success("Sixta resumed") })
              }
            >
              Resume
            </Button>
          ) : null}
          {!paste && connected ? (
            <Button type="button" variant="ghost" size="sm" onClick={() => setDialog("disable")}>
              Disable
            </Button>
          ) : null}
          {paste && status.state !== "not_connected" ? (
            <Button type="button" variant="ghost" size="sm" onClick={() => setDialog("disconnect")}>
              Disconnect
            </Button>
          ) : null}
        </div>
      ) : null}
      <InlineError message={toggle.error?.message} />
      {admin ? (
        <>
          <EnableDialog
            organization={organization}
            open={dialog === "enable"}
            onOpenChange={(open) => setDialog(open ? "enable" : null)}
          />
          <DisableDialog
            open={dialog === "disable"}
            onOpenChange={(open) => setDialog(open ? "disable" : null)}
          />
          <DisconnectDialog
            organization={organization}
            open={dialog === "disconnect"}
            onOpenChange={(open) => setDialog(open ? "disconnect" : null)}
          />
        </>
      ) : null}
    </Card>
  );
}

/** One line on what the state means and who set it. */
function StateNote({ status }: { status: SixtaStatus }) {
  const since = formatDate(status.enabledAt);
  const by = status.enabledBy
    ? `${status.source === "pasted" ? "Token pasted" : "Enabled"} by ${status.enabledBy}${since ? ` on ${since}` : ""}`
    : null;

  if (status.state === "paused") {
    return (
      <p className="text-sm text-muted-foreground">
        Paused. Sixta reads nothing new and keeps what it found.
        {by ? ` ${by}.` : null}
      </p>
    );
  }
  if (status.state === "disabled") {
    return (
      <p className="text-sm text-muted-foreground">
        Sixta is off for this organization.{" "}
        {status.mode === "paste" ? "Paste a token to start again." : "Enable it to start again."}
      </p>
    );
  }

  return by ? <p className="text-xs text-muted-foreground">{by}.</p> : null;
}

/** The allowance, and once it is spent one line on when full reads come back. */
function Meter({ allowance }: { allowance: SixtaAllowance }) {
  const link = safeLink(allowance.talkToSixtaUrl);
  const resumes = formatDate(allowance.resetsAt);

  return (
    <div className="space-y-1.5">
      <p className="text-sm">
        Sixta reads: <span className="font-mono">{allowance.used}</span> of{" "}
        <span className="font-mono">{allowance.limit}</span> this month
      </p>
      {allowance.synthesis ? null : (
        <p className="flex items-start gap-2 text-sm text-muted-foreground">
          <Clock className="mt-0.5 size-3.5 shrink-0" strokeWidth={1.5} aria-hidden="true" />
          <span>
            {resumes ? (
              <>
                Full reads resume on <span className="font-mono">{resumes}</span>.
              </>
            ) : (
              "Full reads resume when the allowance resets."
            )}
            {link ? (
              <>
                {" "}
                <a
                  href={link}
                  target="_blank"
                  rel="noreferrer"
                  className="inline-flex items-center gap-1 rounded-md font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                >
                  Talk to Sixta
                  <ExternalLink className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
                </a>
              </>
            ) : null}
          </span>
        </p>
      )}
    </div>
  );
}

/**
 * The paste field of a self-hosted control plane. The token lives in this
 * component's state only until the form is submitted: the field is cleared at
 * once, whatever the answer, so a refused token is typed again.
 */
function TokenForm() {
  const id = useId();
  const [token, setToken] = useState("");
  const save = useSaveSixtaToken();
  const [refused, setRefused] = useState<string>();
  const trimmed = token.trim();

  return (
    <form
      className="space-y-3"
      onSubmit={(event) => {
        event.preventDefault();
        if (trimmed === "") {
          return;
        }
        setRefused(undefined);
        // The mutation keeps its variable, the token, for as long as it is
        // held. Reset it once it settles and keep the refusal sentence here.
        save.mutate(trimmed, {
          onSuccess: () => toast.success("Sixta connected"),
          onError: (error) => setRefused(error.message),
          onSettled: () => save.reset(),
        });
        setToken("");
      }}
    >
      <Field
        id={id}
        label="Sixta token"
        help="Paste the token from your Sixta account. PDS stores it for the organization, and it never comes back on screen."
      >
        {(props) => (
          <Input
            {...props}
            className="font-mono"
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={token}
            onChange={(event) => setToken(event.target.value)}
          />
        )}
      </Field>
      <InlineError message={refused} />
      <div className="flex flex-wrap items-center gap-3">
        <Button
          type="submit"
          variant="outline"
          size="sm"
          disabled={trimmed === ""}
          loading={save.isPending}
        >
          {save.isPending ? "Connecting..." : "Connect"}
        </Button>
        <a
          href={sixtaUrl}
          target="_blank"
          rel="noreferrer"
          className="inline-flex items-center gap-1 rounded-md text-sm font-medium text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          Get a token from Sixta
          <ExternalLink className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
        </a>
      </div>
    </form>
  );
}

function EnableDialog({
  organization,
  open,
  onOpenChange,
}: {
  organization: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const enable = useSixtaAction();

  function change(next: boolean) {
    if (!next) {
      enable.reset();
    }
    onOpenChange(next);
  }

  return (
    <Dialog open={open} onOpenChange={change}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Enable Sixta</DialogTitle>
          <DialogDescription>{dataStatement(organization)}</DialogDescription>
        </DialogHeader>
        <InlineError message={enable.error?.message} />
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => change(false)}>
            Cancel
          </Button>
          <Button
            type="button"
            loading={enable.isPending}
            onClick={() =>
              enable.mutate("enable", {
                onSuccess: () => {
                  toast.success("Sixta enabled");
                  change(false);
                },
              })
            }
          >
            {enable.isPending ? "Enabling..." : "Enable"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DisableDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const disable = useSixtaAction();

  function change(next: boolean) {
    if (!next) {
      disable.reset();
    }
    onOpenChange(next);
  }

  return (
    <Dialog open={open} onOpenChange={change}>
      <DialogContent onEscapeKeyDown={(event) => event.preventDefault()}>
        <DialogHeader>
          <DialogTitle>Disable Sixta</DialogTitle>
          <DialogDescription>
            Sixta stops reading your databases and deletes what it holds. The Sixta findings stored
            in PDS are deleted. History lines stay. An admin can enable Sixta again later.
          </DialogDescription>
        </DialogHeader>
        <InlineError message={disable.error?.message} />
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => change(false)}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            loading={disable.isPending}
            onClick={() =>
              disable.mutate("disable", {
                onSuccess: () => {
                  toast.success("Sixta disabled");
                  change(false);
                },
              })
            }
          >
            {disable.isPending ? "Disabling..." : "Disable"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DisconnectDialog({
  organization,
  open,
  onOpenChange,
}: {
  organization: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const disconnect = useDisconnectSixta();

  function change(next: boolean) {
    if (!next) {
      disconnect.reset();
    }
    onOpenChange(next);
  }

  return (
    <Dialog open={open} onOpenChange={change}>
      <DialogContent onEscapeKeyDown={(event) => event.preventDefault()}>
        <DialogHeader>
          <DialogTitle>Disconnect Sixta</DialogTitle>
          <DialogDescription>
            PDS forgets the Sixta token for everyone in {organization}. The Sixta findings stored in
            PDS are deleted. History lines stay. The token stays valid at Sixta until you revoke it
            there.
          </DialogDescription>
        </DialogHeader>
        <InlineError message={disconnect.error?.message} />
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => change(false)}>
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            loading={disconnect.isPending}
            onClick={() =>
              disconnect.mutate(undefined, {
                onSuccess: () => {
                  toast.success("Sixta disconnected");
                  change(false);
                },
              })
            }
          >
            {disconnect.isPending ? "Disconnecting..." : "Disconnect"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
