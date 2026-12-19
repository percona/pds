export type SlackUnavailableReason = "not_configured" | "off";

/** What the control plane says about the organization's Slack connection. Never a token. */
export type SlackConnectionStatus = {
  available: boolean;
  reason?: SlackUnavailableReason;
  connected: boolean;
  workspaceName?: string;
  installedBy?: string;
  installedAt?: string;
  /** Slack rejected the connection's refresh token. Reconnecting the same workspace keeps its state. */
  broken?: boolean;
};

/** How the install callback ended, as the control plane puts it in the address. */
export type SlackInstallResult = "connected" | "not_saved" | "taken";
