/** How feedback reaches the PDS team from this control plane. */
export type FeedbackChannel = {
  /** True when the control plane emails feedback itself. */
  available: boolean;
  /** Where people write when it cannot. */
  address: string;
};

export type SendFeedbackInput = {
  message: string;
  /** The console path the message was written on. */
  page: string;
};
