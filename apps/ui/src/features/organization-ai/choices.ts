import type { AiAccess, SlackConversations } from "./types";

export const accessLabels: Record<AiAccess, string> = {
  read: "Read only",
  change: "Read and change",
  change_delete: "Read, change and delete",
};

export const accessChoices: { id: AiAccess; hint: string }[] = [
  { id: "read", hint: "List databases and read metrics, alerts and logs." },
  { id: "change", hint: "Also create, scale, back up and restore databases." },
  { id: "change_delete", hint: "Also delete databases." },
];

export const slackChoices: { id: SlackConversations; label: string; hint: string }[] = [
  {
    id: "off",
    label: "Off",
    hint: "People keep their links, and alerts still arrive. Questions get a short notice.",
  },
  {
    id: "read",
    label: "Read",
    hint: "People can ask questions in Slack. Changes stay in the console.",
  },
  { id: "change", label: "Change", hint: "People can also ask for changes in Slack." },
];
