export type ApplicationState =
  | 'RUNNING'
  | 'COMPLETED'
  | 'FAILED'
  | 'SUBMISSION_FAILED'
  | 'PENDING'
  | 'SUBMITTED'
  | 'FAILING'
  | 'UNKNOWN'
  | 'KILLED'
  | 'DELETED';

export type UserRole = 'viewer' | 'admin';
export type Locale = 'zh-CN' | 'en-US';

export interface UserAccount {
  permissions?: import('./permissions').TenantPermissions;
	 tenantId?: string;
  id: string;
  username: string;
  displayName: string;
  email: string;
  role: UserRole;
  namespaces: string[];
  authSource: 'local' | 'oidc' | 'mock';
  disabled: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface CreateUserInput {
	 tenantId?: string;
  username: string;
  displayName: string;
  email: string;
  role: 'viewer' | 'admin';
  namespaces: string[];
  password: string;
}

export interface UpdateUserInput {
	 tenantId?: string;
  displayName?: string;
  email?: string;
  role?: 'viewer' | 'admin';
  namespaces?: string[];
  disabled?: boolean;
  password?: string;
}

export interface ResourceAmount {
  cpu: number;
  memoryGiB: number;
}

export interface PodResource {
  request: ResourceAmount;
  current?: ResourceAmount;
  peak?: ResourceAmount;
}

export interface MetricPoint {
  time: string;
  cpu: number;
  memoryGiB: number;
}

export interface LogEntry {
  timestamp: string;
  line: string;
  labels?: Record<string, string>;
}

export interface ExecutorPod {
  name: string;
  state: 'RUNNING' | 'PENDING' | 'SUCCEEDED' | 'FAILED' | 'TERMINATED';
  rawState?: string;
  resources: PodResource;
  node?: string;
  nodePool?: 'baseline' | 'autoscale';
  startedAt?: string;
  restarts: number;
}

export interface KubernetesEvent {
  id: string;
  type: 'Normal' | 'Warning';
  reason: string;
  message: string;
  source: string;
  timestamp: string;
  count: number;
}

export interface OperationAudit { tenantId?:string; sqlDetails?:Record<string,unknown>;
  id: string;
  applicationName: string;
  namespace: string;
  operator: string;
  operation: string;
  reason?: string;
  timestamp: string;
  result: 'SUCCESS' | 'FAILED';
  message: string;
}

export interface ApplicationDiagnostic {
  code: string;
  severity: 'info' | 'warning' | 'error';
  summary: string;
  detail?: string;
  recommendation?: string;
}

export interface LifecycleEvent {
  time: string;
  type: string;
  title: string;
  detail?: string;
}

export interface ManifestPreview {
  name: string;
  namespace: string;
  originalYaml: string;
  serverYaml: string;
  warnings: string[];
  dryRunAccepted: boolean;
}

export interface ApplicationChange {
  type: 'ADDED' | 'MODIFIED' | 'DELETED';
  namespace: string;
  name: string;
  resourceVersion?: string;
  timestamp: string;
}

export interface SparkApplication {
  id: string;
  name: string;
  namespace: string;
  cluster: string;
  owner: string;
  state: ApplicationState;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
  image: string;
  sparkVersion: string;
  sparkApplicationId?: string;
  sparkUiAvailable?: boolean;
  eventLogEnabled?: boolean;
  submissionId: string;
  driverPod: string;
  driverNode?: string;
  driverNodePool?: 'baseline' | 'autoscale';
  driver: PodResource;
  executors: ExecutorPod[];
  metrics: MetricPoint[];
  events: KubernetesEvent[];
  logs: string[];
  yaml: string;
  pendingReason?: string;
  errorMessage?: string;
  historical?: boolean;
  lastObservedAt?: string;
  diagnostics?: ApplicationDiagnostic[];
  lifecycle?: LifecycleEvent[];
}

export interface DashboardSummary {
	applications?: SparkApplication[];
  total: number;
  byState: Partial<Record<ApplicationState, number>>;
  requested: ResourceAmount;
  used: ResourceAmount;
  capacity: ResourceAmount;
  resourcePools?: { fixed: OverviewPoolUsage; elastic: OverviewPoolUsage };
  metricsAvailable: boolean;
  nodePools: { baseline: number; autoscale: number; pending: number };
  history: { submitted: number; failed: number; from: string; to: string };
}

export interface OverviewPoolUsage {
  allocation?: {
    otherRequested: ResourceAmount;
    systemReserved: ResourceAmount;
    unschedulable: ResourceAmount;
    capacity?: ResourceAmount;
    remaining?: ResourceAmount;
    nodeUsed?: ResourceAmount;
  };
  requested: ResourceAmount;
  used: ResourceAmount;
  metricsAvailable: boolean;
}

export interface ApplicationFilters {
  keyword?: string;
  state?: string;
 scope?:string;
  owner?: string;
  namespace?: string;
  from?: string;
  to?: string;
	page?: number;
	pageSize?: number;
	sort?: 'name' | 'owner' | 'state' | 'createdAt' | 'finishedAt';
	direction?: 'asc' | 'desc';
	favorite?: boolean;
}

export interface ApplicationList { items: SparkApplication[]; page: number; pageSize: number; total: number }
export interface TemplateParameter { name: string; description?: string; type: 'string' | 'integer' | 'number' | 'boolean'; required: boolean; default?: string; enum?: string[]; pattern?: string }
export interface TemplateVersion { version: number; manifest: string; parameters?: TemplateParameter[]; createdBy: string; createdAt: string }
export interface ApplicationTemplate { id: string; name: string; description?: string; namespace: string; manifest: string; parameters: TemplateParameter[]; version: number; maxVersion?: number; disabled: boolean; createdBy: string; createdAt: string; updatedAt: string; versions?: TemplateVersion[] }
export interface ApplicationFavorite { namespace: string; application: string }
export interface BatchActionItem { uid?: string; namespace: string; name: string; allowed?: boolean; reason?: string }
export interface BatchActionResult { operation: string; items: OperationAudit[] }
export type AlertRuleType = 'failure' | 'pending' | 'resource' | 'retries' | 'diagnostic';
export interface AlertRule { id: string; name: string; type: AlertRuleType; namespaces: string[]; enabled: boolean; version: number; thresholdMinutes?: number; thresholdValue?: number; minimumRetries?: number; diagnosticCodes?: string[]; severity: 'info' | 'warning' | 'error'; notifyWebhook: boolean; createdBy: string; createdAt: string; updatedAt: string }
export interface ApplicationAlert { id: string; ruleId: string; ruleName: string; namespace: string; applicationName: string; fingerprint: string; severity: 'info' | 'warning' | 'error'; status: 'active' | 'acknowledged' | 'silenced' | 'recovered'; summary: string; evidence: string[]; confidence: string; recommendation?: string; firstSeenAt: string; lastSeenAt: string; acknowledgedBy?: string; acknowledgedAt?: string; silencedUntil?: string; recoveredAt?: string }
export interface FailureFingerprint { fingerprint: string; code: string; count: number; lastSeenAt: string; sampleApplication: string; namespace: string; severity: string; recommendation?: string }

export interface DriverLogQuery {
  source: 'kubernetes' | 'loki';
  mode: 'tail' | 'range';
  limit: number;
  startLine?: number;
  endLine?: number;
  from?: string;
  to?: string;
  direction?: 'forward' | 'backward';
}
export interface DriverLogWindow {
  source: string;
  mode: string;
  lines: string[];
  startLine: number;
  endLine: number;
  hasMore: boolean;
  byteLimit: boolean;
  limit: number;
}
export interface SparkApplicationService {
  getDriverLogs(namespace: string, name: string, query: DriverLogQuery): Promise<DriverLogWindow>;
  getSummary(filters?: ApplicationFilters): Promise<DashboardSummary>;
  listApplications(filters?: ApplicationFilters): Promise<SparkApplication[]>;
  getApplication(namespace: string, name: string, section?:string): Promise<SparkApplication>;
  getApplicationMetrics(namespace: string, name: string, from: string, to: string): Promise<MetricPoint[]>;
  getExecutorLogs(namespace: string, application: string, pod: string, from: string, to: string, direction: 'forward' | 'backward'): Promise<LogEntry[]>;
  submitApplication(namespace: string, yaml: string, operator: string): Promise<SparkApplication>;
  dryRunApplication(namespace: string, yaml: string, operator: string): Promise<ManifestPreview>;
  prepareApplication(namespace: string, name: string, mode: 'clone' | 'retry'): Promise<ManifestPreview>;
  getAudit(): Promise<OperationAudit[]>;
  killApplication(namespace: string, name: string, operator: string, reason?: string): Promise<OperationAudit>;
  deleteApplication(namespace: string, name: string, operator: string, reason?: string): Promise<OperationAudit>;
  purgeApplicationHistory(namespace: string, id: string, operator: string, reason?: string): Promise<OperationAudit>;
  reset(): Promise<void>;
}
