import { Hash, Lock } from "lucide-react";
import { useId, useState } from "react";
import { toast } from "sonner";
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
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/native-select";
import { Skeleton } from "@/components/ui/skeleton";
import {
  useMapTeam,
  useSlackChannels,
  useSlackMappings,
  useUnmapTeam,
} from "../hooks/use-slack-connection";
import type { SlackMappings, SlackTeamMapping } from "../types";

const eventLabels: Record<string, string> = {
  alert_critical: "Critical alerts",
  alert_warning: "Warnings",
  backup_failed: "Failed backups",
  restore_failed: "Failed restores",
  stopped_reporting: "Stopped reporting",
};

function eventLabel(event: string): string {
  return eventLabels[event] ?? event;
}

/**
 * Each Team's Slack channel and the events that go there. The app never joins a
 * channel itself, so the picker lists only the channels it was invited to.
 */
export function TeamChannels() {
  const { data, error, isPending } = useSlackMappings();
  const [editing, setEditing] = useState<SlackTeamMapping | null>(null);
  const headingId = useId();

  if (isPending) {
    return <Skeleton className="h-32 w-full" data-testid="team-channels-skeleton" />;
  }
  if (error) {
    return (
      <Card className="px-5 py-6" data-testid="team-channels-error">
        <p className="text-sm text-muted-foreground">{error.message}</p>
      </Card>
    );
  }

  return (
    <Card
      role="region"
      aria-labelledby={headingId}
      className="flex flex-col gap-4 p-5"
      data-testid="team-channels"
    >
      <div className="space-y-1">
        <h2 id={headingId} className="text-sm font-semibold">
          Team channels
        </h2>
        <p className="text-sm text-muted-foreground">
          Each team sends its alerts to one Slack channel. Choose which events go there.
        </p>
      </div>
      <ul className="divide-y divide-border">
        {data.teams.map((team) => (
          <TeamRow key={team.teamId} team={team} onEdit={() => setEditing(team)} />
        ))}
      </ul>
      {editing ? (
        <MappingDialog
          team={editing}
          mappings={data}
          onClose={() => setEditing(null)}
          key={editing.teamId}
        />
      ) : null}
    </Card>
  );
}

function TeamRow({ team, onEdit }: { team: SlackTeamMapping; onEdit: () => void }) {
  const unmap = useUnmapTeam();
  const mapped = Boolean(team.channelId);

  return (
    <li className="flex items-center justify-between gap-3 py-3">
      <div className="min-w-0 space-y-0.5">
        <p className="truncate text-sm font-medium">{team.teamName}</p>
        {mapped ? (
          <>
            <p className="flex items-center gap-1 text-sm">
              {team.private ? (
                <Lock className="size-3.5" strokeWidth={1.5} aria-label="Private channel" />
              ) : (
                <Hash className="size-3.5" strokeWidth={1.5} aria-hidden="true" />
              )}
              <span>{team.channelName}</span>
            </p>
            <p className="text-xs text-muted-foreground">
              {(team.events ?? []).map(eventLabel).join(", ")}
            </p>
          </>
        ) : (
          <p className="text-sm text-muted-foreground">No channel</p>
        )}
        {unmap.error ? (
          <p role="alert" className="text-sm text-destructive">
            {unmap.error.message}
          </p>
        ) : null}
      </div>
      <div className="flex shrink-0 gap-2">
        <Button type="button" variant="outline" size="sm" onClick={onEdit}>
          {mapped ? "Change channel" : "Map channel"}
        </Button>
        {mapped ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            loading={unmap.isPending}
            onClick={() =>
              unmap.mutate(team.teamId, { onSuccess: () => toast.success("Channel removed") })
            }
          >
            Remove channel
          </Button>
        ) : null}
      </div>
    </li>
  );
}

function MappingDialog({
  team,
  mappings,
  onClose,
}: {
  team: SlackTeamMapping;
  mappings: SlackMappings;
  onClose: () => void;
}) {
  const channelId = useId();
  const channels = useSlackChannels(true);
  const save = useMapTeam();
  const [channel, setChannel] = useState(team.channelId ?? "");
  const [events, setEvents] = useState<string[]>(team.events ?? mappings.defaultEvents);
  const [shared, setShared] = useState<string | null>(null);

  const submit = (confirmShared: boolean) =>
    save.mutate(
      {
        teamId: team.teamId,
        channelId: channel,
        events: mappings.events.filter((event) => events.includes(event)),
        confirmShared,
      },
      {
        onSuccess: () => {
          toast.success("Channel saved");
          onClose();
        },
        onError: (error) => setShared(error.code === "ErrConflict" ? error.message : null),
      },
    );

  const toggle = (event: string, on: boolean) => {
    setShared(null);
    setEvents(on ? [...events, event] : events.filter((known) => known !== event));
  };

  return (
    <Dialog open onOpenChange={(open) => (open ? undefined : onClose())}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Slack channel for {team.teamName}</DialogTitle>
          <DialogDescription>
            Only channels PDS was invited to are listed. To add one, open the channel in Slack and
            run /invite @PDS.
          </DialogDescription>
        </DialogHeader>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor={channelId}>Channel</Label>
          <NativeSelect
            id={channelId}
            className="w-full"
            value={channel}
            disabled={channels.isPending}
            onChange={(event) => {
              setShared(null);
              setChannel(event.target.value);
            }}
          >
            <option value="">Select a channel</option>
            {(channels.data ?? []).map((option) => (
              <option key={option.id} value={option.id}>
                {`# ${option.name}${option.private ? " (private)" : ""}`}
              </option>
            ))}
          </NativeSelect>
          {channels.error ? (
            <p role="alert" className="text-sm text-destructive">
              {channels.error.message}
            </p>
          ) : null}
        </div>

        <fieldset className="space-y-2">
          <legend className="text-sm font-medium">Events</legend>
          {mappings.events.map((event) => (
            <EventCheckbox
              key={event}
              event={event}
              checked={events.includes(event)}
              onChange={(on) => toggle(event, on)}
            />
          ))}
        </fieldset>

        {shared ? (
          <p role="alert" className="text-sm">
            {shared}
          </p>
        ) : save.error ? (
          <p role="alert" className="text-sm text-destructive">
            {save.error.message}
          </p>
        ) : null}

        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose}>
            Cancel
          </Button>
          {shared ? (
            <Button type="button" loading={save.isPending} onClick={() => submit(true)}>
              Share channel
            </Button>
          ) : (
            <Button
              type="button"
              loading={save.isPending}
              disabled={!channel || events.length === 0}
              onClick={() => submit(false)}
            >
              Save
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function EventCheckbox({
  event,
  checked,
  onChange,
}: {
  event: string;
  checked: boolean;
  onChange: (on: boolean) => void;
}) {
  const id = useId();

  return (
    <div className="flex items-center gap-2">
      <input
        id={id}
        type="checkbox"
        className="size-4 accent-primary"
        checked={checked}
        onChange={(change) => onChange(change.target.checked)}
      />
      <Label htmlFor={id}>{eventLabel(event)}</Label>
    </div>
  );
}
