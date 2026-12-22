export type EnvironmentStatus = "connected" | "unreachable" | "pending";

/** Whether the customer connected the environment or PDS built it in their AWS account. */
export type EnvironmentOrigin = "connected" | "managed";

/**
 * How AWS sells a managed environment's worker nodes: at the on-demand price, or as Spot
 * instances that cost less and that AWS can take back.
 */
export type CapacityType = "ON_DEMAND" | "SPOT";

/** How an environment is as a whole. A connected one is only ready or degraded. */
export type EnvironmentState = "creating" | "ready" | "degraded" | "failed" | "deleting" | "lost";

export type PhaseStatus = "pending" | "running" | "waiting" | "succeeded" | "failed";

export type RunProgress = "in_progress" | "waiting" | "failed" | "blocked" | "ready" | "cancelled";

/** One of the four phases of a create. A delete has none. */
export type Phase = { name: string; status: PhaseStatus };

/** An AWS refusal, in the shape every surface shares. */
export type Refusal = { reason: string; service?: string; item?: string; region?: string };

/** Why a run stopped, as one safe sentence and the one thing to do about it. */
export type RunFailure = { sentence: string; action: string; refusal?: Refusal };

export type Provisioning = {
  run: { id: number; kind: string; status: string; startedAt: string; finishedAt?: string };
  progress: RunProgress;
  /** The sentence of a run paused on an AWS account that does not work. */
  message?: string;
  phases: Phase[];
  failure?: RunFailure;
};

/** What starting or retrying a run, or deleting an environment, answers. */
export type RunStarted = { run: Provisioning["run"]; provisioning: Provisioning };

export type ManagedCreated = { environment: Environment; run: Provisioning["run"] };

/** What the list says about a support access window that is opening or open. */
export type SupportSummary = {
  state: "opening" | "open";
  level: "readOnly" | "admin";
  expiresAt: string;
};

/** One resource found changed in AWS outside PDS. PDS reports it and changes nothing. */
export type Drift = { resource: string; detail: string };

/** When upgrades may start: a day (0 is Sunday) and hour in a time zone, and the next open window. */
export type MaintenanceWindow = {
  day: number;
  hour: number;
  timeZone: string;
  nextStart: string;
  nextEnd: string;
};

/** What the control plane knows about a managed environment's upgrades, drift and loss. */
export type Lifecycle = {
  chartVersion?: string;
  pendingChartVersion?: string;
  skippedChartVersion?: string;
  deferred: boolean;
  deferredUntil?: string;
  maintenanceWindow: MaintenanceWindow;
  templateRevision: number;
  latestTemplateRevision: number;
  templateOutOfDate: boolean;
  templateSummary?: string;
  kubernetesVersion?: string;
  kubernetesUpgradeAvailable: boolean;
  drift: Drift[];
  driftCheckedAt?: string;
  lost: boolean;
  lostReason?: string;
  lostAt?: string;
};

export type RunKind = "upgrade_pds" | "upgrade_kubernetes" | "rebuild";

export type StartRunInput = {
  kind: RunKind;
  kubernetesVersion?: string;
  confirmNodeGroupReplace?: boolean;
};

/** One change an update would make to the stack. */
export type UpdateChange = { resource: string; type: string; action: string; replacement: string };

/** What an update would do. One that replaces the network or the Kubernetes cluster is never started. */
export type UpdatePreview = {
  replacesNetwork: boolean;
  replacesNodeGroup: boolean;
  changes: UpdateChange[];
};

/** What Remove from PDS only leaves in the AWS account. */
export type Remains = {
  accountId?: string;
  region: string;
  stackName: string;
  eksName: string;
  bucket?: string;
};

/**
 * One node as its environment's agent reported it. CPU is in millicores and
 * memory in bytes. A label the node does not carry is absent.
 */
export type NodeCapacity = {
  instanceType?: string;
  region?: string;
  allocatableCpuMillis: number;
  allocatableMemoryBytes: number;
  requestedCpuMillis: number;
  requestedMemoryBytes: number;
};

/** The nodes an agent last reported, and when. Absent when the agent reports none. */
export type EnvironmentCapacity = { at: string; nodes: NodeCapacity[] };

export type Environment = {
  name: string;
  namespace?: string;
  status: EnvironmentStatus;
  lastSeen?: string;
  /** The Team the environment belongs to. Present when the list covers every Team. */
  team?: string;
  /** The support access window while one is opening or open. */
  supportAccess?: SupportSummary;
  origin?: EnvironmentOrigin;
  state?: EnvironmentState;
  /** The AWS account a managed environment was built through. */
  connectionId?: string;
  region?: string;
  /** The node group a managed environment was created with. A connected one has neither. */
  nodeType?: string;
  nodeCount?: number;
  /** Absent means on-demand: a connected environment, or a control plane that predates Spot. */
  capacityType?: CapacityType;
  provisioning?: Provisioning;
  lifecycle?: Lifecycle;
  /** What the agent last read of the environment's nodes. Absent means unknown. */
  capacity?: EnvironmentCapacity;
  /** It joined with --local: its owner runs the Kubernetes cluster and nothing was made in AWS. */
  local?: boolean;
};

/**
 * What the environments list answers. The connect guide carries the addresses this
 * control plane is reachable at; this route is polled by every signed in
 * client, so it stays to what the environments page renders.
 */
export type EnvironmentSnapshot = {
  environments: Environment[];
};

export type ConnectGuide = {
  hubUrl?: string;
  gitUrl?: string;
  githubOrg?: string;
  namespace?: string;
  clusterRegion?: string;
};

export type JoinToken = {
  environment: string;
  token: string;
  command?: string;
  hubUrl?: string;
  region?: string;
  expiresAt?: string;
};

/**
 * How far monitoring is reachable. Cluster only is the default. Private and
 * public put it behind a cloud load balancer, internal or internet facing, the
 * same words a database uses.
 */
export type MonitoringAccessChoice = "cluster" | "private" | "public";

/** What the control plane lets an operator change about an environment's monitoring. */
export type MonitoringSettings = {
  access: MonitoringAccessChoice;
  /** The addresses the load balancer admits. Empty while access is cluster only. */
  sourceRanges?: string[];
  cpuMillicores: number;
  memoryMi: number;
  storageGi: number;
};

/**
 * Where an environment's monitoring login lives. It carries commands, never a
 * password: the control plane does not hold one for an environment it does not run.
 */
export type MonitoringAccess = {
  username: string;
  passwordCommand: string;
  portForwardCommand: string;
  /** Where the cloud says monitoring can be opened. Empty until it assigns one. */
  address: string;
  /** The address to sign in at: the environment's own when it has one. */
  url: string;
  /** The local end of the port-forward, for someone with access to the environment. */
  tunnelUrl: string;
};

export type Monitoring = {
  settings: MonitoringSettings;
  access: MonitoringAccess;
};
