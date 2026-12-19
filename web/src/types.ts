// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

export type DockurOptions = {
  username?: string;
  password?: string;
  hostname?: string;
  language?: string;
  region?: string;
  keyboard?: string;
  productKey?: string;
  domain?: string;
  domainOu?: string;
  autologin?: boolean;
  audio?: boolean;
  secureBoot?: boolean;
  /** Legacy (directory name under the machine dir); shown read-only, never sent by the console. */
  sharedDir?: string;
  oemDir?: string;
  shared?: boolean;
  oemScript?: string;
  jobAgent?: boolean;
  publicBind?: boolean;
  rdpPort?: number;
  consolePort?: number;
  command?: string;
  customIso?: string;
  edition?: string;
  extraDisksGiB?: number[];
};

export type Initialization = { username?: string; sshAuthorizedKeys?: string[] };

export type MachineSpec = {
  name: string;
  image: string;
  initialization?: Initialization;
  compute: { cpu: number; memoryMiB: number };
  disk: { sizeGiB: number; storageClass?: string };
  network?: { networkId?: string };
  ttlMinutes?: number;
  labels?: Record<string, string>;
  dockur?: DockurOptions;
};

export type Condition = { type: string; status: string; reason?: string; message?: string };

export type Machine = {
  id: string;
  project: string;
  provider: string;
  state: string;
  spec: MachineSpec;
  providerRef?: { provider: string; namespace?: string; name: string };
  ipAddresses?: string[];
  consoleUrl?: string;
  rdpHost?: string;
  rdpPort?: number;
  rdpUsername?: string;
  progressPercent?: number;
  message?: string;
  conditions?: Condition[];
  createdAt: string;
  updatedAt?: string;
  expiresAt?: string;
  /** Lifecycle actions accepted now (start, stop, restart, snapshot, delete). */
  allowedActions?: string[];
  /** Present when the machine is delete protected. */
  protection?: { reason?: string; setBy?: string; setAt?: string };
  /** Returned once, on create, when dockur.password was left empty. */
  generatedPassword?: string;
};

export type Snapshot = { id: string; name: string; state: string; message?: string; createdAt: string };

export type Image = {
  id: string;
  name: string;
  version: string;
  family: string;
  description: string;
  os?: string;
  architecture?: string;
  defaultUser?: string;
  providers?: string[];
  minCpu: number;
  minMemoryMiB: number;
  defaultDiskGiB: number;
  tags?: string[];
  availability?: 'stored' | 'on-demand' | 'catalog' | string;
  storageSource?: string;
  storageNamespace?: string;
  storagePath?: string;
  ready: boolean;
  certified?: boolean;
  validationScore?: number;
};

export type Capabilities = {
  provider: string;
  snapshots: boolean;
  networks: boolean;
  ttl: boolean;
  liveMigration: boolean;
  console: boolean;
  goldenImages: boolean;
};

export type Me = {
  name: string;
  role?: string;
  projects?: string[];
  grants?: Record<string, string>;
  /** How this browser signed in: apikey, sso, proxy or disabled. */
  method?: string;
  /** When a browser SSO session ends (RFC 3339). */
  expiresAt?: string;
};

export type Summary = {
  project: string;
  provider: string;
  machines: number;
  running: number;
  stopped: number;
  attention: number;
  cpu: number;
  memoryMiB: number;
  groupBy?: string;
  groups?: SummaryGroup[];
};

export type SummaryGroup = {
  value: string;
  machines: number;
  running: number;
  stopped: number;
  attention: number;
  cpu: number;
  memoryMiB: number;
};

export type BulkAction = 'start' | 'stop' | 'snapshot' | 'delete';

export type BulkResult = {
  id: string;
  name?: string;
  ok: boolean;
  state?: string;
  snapshotId?: string;
  error?: { code?: string; message?: string };
};

export type BulkResponse = {
  project: string;
  action: BulkAction;
  dryRun?: boolean;
  total: number;
  succeeded: number;
  failed: number;
  results: BulkResult[];
};

export type InventorySnapshot = Snapshot & { machineId: string; machineName: string; scheduleId?: string };

export type SnapshotInventory = {
  project: string;
  items: InventorySnapshot[];
  total: number;
  machines: number;
  errors?: { machineId: string; error: { code?: string; message?: string } }[];
};

export type Schedule = {
  id: string;
  machineId: string;
  action: 'start' | 'stop' | 'restart' | 'snapshot';
  cron: string;
  timezone: string;
  snapshotName?: string;
  enabled: boolean;
  nextRunAt?: string;
  lastRunAt?: string;
  lastResult?: string;
  lastError?: string;
  retain?: number;
  snapshotIds?: string[];
  maxFailures?: number;
  consecutiveFailures?: number;
  disabledReason?: string;
};

export type CloudEvent = {
  id: string;
  type: string;
  subject?: string;
  time?: string;
  data?: { name?: string; machineId?: string; project?: string; [k: string]: unknown };
};

export type JobStep = { label: string; state: string; detail?: string };
export type JobLog = { time?: string; level?: string; message?: string };
export type Job = {
  id: string;
  kind: string;
  name: string;
  state: string;
  project?: string;
  message?: string;
  progressPercent?: number;
  consoleUrl?: string;
  steps?: JobStep[];
  logs?: JobLog[];
};

export type GoldenBuild = {
  id: string;
  state: string;
  phase?: string;
  progressPercent?: number;
  message?: string;
  outputPath?: string;
  consoleUrl?: string;
  certified?: boolean;
  validationScore?: number;
  passportPath?: string;
  bootstrapState?: string;
  bootstrapMessage?: string;
  dataSource?: string;
};

export type DoctorFinding = { check: string; status: string; message: string; hint?: string };
export type DoctorReport = { provider?: string; healthy: boolean; findings?: DoctorFinding[] };

export type Probe = { name: string; status: string; message: string; latencyMs?: number; hint?: string };

export type AtlasSettings = {
  enabled?: boolean;
  baseUrl?: string;
  product?: string;
  preferAtlas?: boolean;
};

export type Settings = {
  healthy?: boolean;
  doctor?: DoctorReport;
  connection?: { probes?: Probe[] };
  runtime?: {
    defaultProject?: string;
    imageNamespace?: string;
    storageClass?: string;
    eventWebhookUrl?: string;
    atlas?: AtlasSettings;
    atlasTokenSet?: boolean;
  };
  system?: {
    provider?: string;
    authMode?: string;
    kubernetesConnected?: boolean;
    kubernetesEndpoint?: string;
    projects?: string[];
    scriptsAvailable?: boolean;
    defaultProjectEnv?: string;
    imageNamespaceEnv?: string;
    settingsConfigFile?: string;
  };
};

export type ConnectionTest = {
  healthy?: boolean;
  doctor?: DoctorReport;
  connection?: { probes?: Probe[] };
};

export type AtlasTest = { healthy?: boolean; probes?: Probe[]; storageClasses?: string[] };

export type StorageClass = {
  name: string;
  backend: string;
  provisioner?: string;
  snapshotCapable?: boolean;
  snapshotClass?: string;
  volumeBindingMode?: string;
};

export type BlockDevice = { path: string; size?: string; model?: string; blocked?: boolean; recommended?: boolean };

export type StorageInventory = {
  config?: { storageClass?: string };
  storageClasses?: StorageClass[];
  scriptsAvailable?: boolean;
  backendsInstalled?: Record<string, boolean>;
  blockDevices?: BlockDevice[];
  setup?: { state?: string };
};

export type List<T> = { items?: T[]; nextCursor?: string };

export type Readiness = {
  machineId: string;
  ready: boolean;
  containerUp: boolean;
  rdpOpen: boolean;
  agentPresent: boolean;
  agentRequired: boolean;
  install?: { phase?: string; percent?: number; message?: string };
  checks?: { name: string; ok: boolean; detail?: string }[];
};

export type SharedFile = { path: string; name: string; size: number; isDir: boolean; modTime?: string };

export type GuestJobState = 'queued' | 'running' | 'succeeded' | 'failed' | 'timed_out' | 'canceled';

export type GuestJob = {
  id: string;
  name?: string;
  shell?: string;
  state: GuestJobState;
  exitCode?: number;
  timeoutSeconds?: number;
  message?: string;
  submittedAt?: string;
  startedAt?: string;
  finishedAt?: string;
  cancelRequested?: boolean;
};
