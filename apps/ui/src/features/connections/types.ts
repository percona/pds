export type ConnectionStatus = {
  configured: boolean;
};

export type ConnectionsStatus = {
  servicenow: ConnectionStatus;
  assistant: ConnectionStatus;
  cursor: ConnectionStatus;
  /** Absent while the sixta flag is off or the control plane keeps no Sixta connections. */
  sixta?: SixtaStatus;
};

/** partner: Enable creates the Sixta organization. paste: an admin pastes a token. */
export type SixtaMode = "partner" | "paste";

export type SixtaState = "not_connected" | "enabled" | "paused" | "disabled";

/** The monthly allowance of full reads. The token never appears in any of this. */
export type SixtaAllowance = {
  used: number;
  limit: number;
  resetsAt?: string;
  /** True while full reads remain. */
  synthesis: boolean;
  talkToSixtaUrl?: string;
};

export type SixtaStatus = {
  mode: SixtaMode;
  state: SixtaState;
  source?: "partner" | "pasted";
  enabledBy?: string;
  enabledAt?: string;
  allowance?: SixtaAllowance;
};

/** The writes that take no body, each a POST to /api/connections/sixta/<action>. */
export type SixtaAction = "enable" | "pause" | "resume" | "disable";

export type ServiceNowInput = {
  clientToken: string;
};

export type AssistantInput = {
  apiKey: string;
  baseUrl?: string;
};

export type CursorInput = {
  apiKey: string;
};

export type ConnectionKind = "servicenow" | "assistant" | "cursor";
