# Projects, workflows and scheduled Spark jobs

SparkApplication and Spark SQL tasks can share a DAG. The scheduler keeps the workflow definition, cursor and run state in PostgreSQL.

<a id="sql-tasks"></a>
## SQL nodes

Enable SQL and grant workflow editing, SQL access and the required object privileges. Select **Spark SQL** in the task editor. Enter SQL or copy a saved version into the workflow. This copy is visible to project readers. Keep credentials out of SQL. The node namespace still controls project access. SQL runs in the configured Kyuubi deployment with the manual, schedule or backfill owner's identity. Re-save the schedule after a workflow version change to approve the new definition.

Each attempt has a unique request key and an isolated session. Dry run checks planning. Runtime grants are checked again for each statement. Statements requiring interactive confirmation cannot run unattended. Use `$[yyyy-MM-dd-1]` or declared `{{name}}` values. Retry can repeat previously committed statements, so use idempotent writes. Follow the query ID in task history to inspect the result with your own permissions.

### Schedule a daily aggregation

Add a **Spark SQL** task after the load step. You can copy the current version of a [saved SQL script](SQL.md#scripts) or enter SQL directly. In **Parameter definitions**, add the string parameter `businessDate` with default `$[yyyy-MM-dd-1]`. A backfill for December 16 reads December 15, even if you run it in January.

```sql
SELECT region, COUNT(*) AS orders, SUM(amount) AS revenue
FROM polaris.analytics.orders
WHERE order_date = DATE '{{businessDate}}'
GROUP BY region;
```

![Spark SQL task with an upstream dependency and a date parameter](../images/workflow-sql-task-1440.png)

## Find a run

Select a project and open workflow or task history. Filter by workflow, trigger, state, operator or time. Only the active tab loads its page. Open a run to retrieve the DAG and tasks. New task records retain the SparkApplication UID so a reused name still links to the original instance.

<a id="access"></a>
## Tenant and permission boundaries

New administrator accounts start in the built-in `admin` tenant (all module permissions); new viewer accounts start in `viewer` (overview and applications only). Upgrades preserve existing user assignments and project ownership, including `default`. Existing tenants without an explicit policy retain legacy effective permissions until an administrator configures the tenant. This avoids migrating or hiding historical projects. Custom tenant assignments survive subsequent OIDC logins; accounts still in their role-default built-in tenant switch to the corresponding default when the mapped OIDC role changes.

Administrators configure namespace access, Spark submission/termination/deletion, templates, workflows/schedules/history (none/read/manage), alerts (none/read/manage) and storage access in **User management → Manage tenants**. These policies apply equally to all accounts in the tenant. The built-in `admin` policy cannot be changed. Administrator roles retain account/tenant management and audit access, but do not bypass data permissions or project tenant boundaries. Viewer roles may receive explicit operational permissions through their tenant. An empty namespace list with All disabled denies namespace access; All means every namespace already configured on the backend, not cluster-wide RBAC.

The SQL tenant setting has two enabled levels. **Run queries** opens the workspace and allows SQL tasks for workflow editors. **Run queries and manage grants** also opens **Table grants**. Both levels require [object grants](SQL.md#grants) to access data.

Workflow manage permission includes configuration, execution, backfill and run control. Namespace authorization is checked for every node. A mixed-namespace workflow is hidden as a whole when any node is unauthorized. Templates remain a namespace-authorized shared library; external/kubectl SparkApplications retain namespace-based visibility. Workflow-created application detail, list, stream and batch-operation access also check tenant ownership. Changing a tenant policy takes effect on subsequent authenticated requests and scheduler checks; it does not terminate existing Spark applications or interrupt streams already in progress. All explicit tenant changes are audited.

## Organizing and running jobs

1. Create a project, then create a workflow inside it.
2. Add SparkApplication YAML nodes or select a specific template version. Set defaults and date expressions in the typed parameter-definition form; there is no separate runtime-values YAML editor. Existing stored overrides remain compatible until the parameter definitions are edited.
3. Drag a border port onto another task to connect, or select upstream tasks in the form. Multiple incoming/outgoing dependencies are supported and reflected in both views. Links automatically choose facing ports based on node positions. Select a link to remove it; keyboard users can press Enter on a port, then select a downstream task. Drag nodes to arrange the DAG. Cycles, unknown dependencies and duplicate IDs are rejected by both UI and backend.
4. Save. Each save creates an immutable version containing the entire DAG, node YAML, selected template version, parameter definitions and values.
5. Use **Run → Dry run & preview** to inspect generated manifests. SparkApplication dispatches also run a Kubernetes server-side dry run before CREATE. Manual execution defaults to the current time as its parameter baseline.

Dependencies require **all upstream tasks to succeed**. Independent branches run concurrently within workflow and global limits. An upstream terminal failure skips its dependants. Node retries are bounded (0–10) with exponential backoff from 10 seconds, capped at five minutes. Configure Spark `restartPolicy: Never` when the workflow should own retries; otherwise the Spark operator's own retries occur inside an orchestration attempt.

Workflow and node policies control **overlapping execution instances**, not the DAG dependency order:

- `parallel`: admit overlapping instances; nodes still honor dependencies and concurrency limits.
- `serial_wait`: queue behind the preceding active workflow, or wait while the same node in another instance is active.
- `serial_discard`: discard the new workflow, or skip the busy node; skipped upstream nodes prevent dependent tasks from running.

Pause stops further dispatch but continues observing already-running Spark jobs. Resume continues pending tasks. Cancel requests the existing Driver deadline-based termination, retains the SparkApplication/Driver for diagnosis, and waits for Kubernetes to report a terminal state. Cluster/API failures or a Driver that cannot be terminated keep the instance `cancelling` with an error message rather than falsely reporting success. **Rerun failed** requeues failed/skipped nodes with a new attempt name and the original frozen configuration/logical time. Successful nodes are not rerun.

The project execution-history page has separate workflow and task tables, filters, and links to application details. Instance names contain a 17-digit creation timestamp (`yyyyMMddHHmmssSSS`) plus an identifier. Task names and manifests are persisted before dispatch.

## Collision-safe SparkApplication names

**Unique application name suffix** defaults on. The suffix contains the UTC logical timestamp, a 64-bit portion of the randomly generated task ID, and the attempt number. The base name is truncated to fit the 63-character DNS-label limit. Retries create a new SparkApplication, preserving the previous failed object for diagnostics.

If disabled, the supplied name is submitted with Kubernetes CREATE, never apply/update. An existing foreign resource causes an explicit conflict, not an overwrite. A resource bearing the same persisted task-instance annotation is recovered after a crash, not submitted again. Disabling suffixes also makes retries conflict with the retained failed object; enable suffixes for retryable jobs.

## Time parameters and Cron

Supported date tokens are `yyyy`, `MM`, `dd`, `HH`, `mm`, `ss`, `SSS`. The date-expression baseline is the persisted scheduled time in the workflow's IANA timezone:

```yaml
businessDate: $[yyyy-MM-dd-1]
previousHour: $[yyyy-MM-dd HH:mm:ss-1/24]
nextDay: $[yyyyMMdd+1]
runTimestamp: $[yyyyMMddHHmmssSSS]
```

Whole offsets use calendar days, preserving local wall time across DST. Fractional offsets use elapsed durations: `-1/24` is one hour, `-1/1440` one minute. Backfill uses each selected occurrence, not the time at which the worker eventually dispatches it. Parameters also support typed `{{name}}` placeholders. Use Kubernetes Secret references; do not place credentials in YAML or parameters.

Schedules support six-field Cron (**second minute hour day-of-month month day-of-week**); existing five-field expressions remain valid and run at second 0. Dropdowns configure second/minute intervals, hourly, daily, weekly, monthly and yearly schedules, with a custom expression option. Cron steps are field-based (`*/7` seconds resets at each minute), not elapsed-duration timers. Monthly dates absent from a month are skipped.

The next-execution preview returns at most ten future occurrences strictly inside the optional validity window (inclusive boundaries), using the configured IANA timezone. If only two executions fit, only two are shown; if none fit, a time range / Cron error is displayed. Changing the Cron, timezone or validity window clears stale preview results. When day-of-month and day-of-week are both restricted, either matching field triggers, following standard Cron OR semantics. Nonexistent DST wall times are skipped; repeated wall times can yield distinct UTC occurrences. Impossible expressions and invalid timezones are rejected. Editing a schedule recalculates its next occurrence from now; already-created runs retain their snapshots.

Second-level occurrences do not guarantee real-time dispatch. The backend polls at `workflows.scheduler.scanInterval` (default `5s`, minimum `1s`); use `1s` for finer scanning and review overlap, misfire and concurrency limits before enabling frequent schedules. The `fire_once` policy locates the latest missed occurrence without iterating through every missed second after prolonged downtime.

Misfire policies: `skip` skips occurrences older than two scan intervals plus one second; `fire_once` creates only the latest missed occurrence; `catch_up` creates up to the configured limit, then skips the remaining backlog and records an audit. Disabled workflows do not accumulate missed runs. The workflow overlap strategy applies to both automatic and manual runs. Backfill preview shows only the first 50 occurrences across at most 366 days. Confirmation persists the entire range and a frozen workflow snapshot without a total instance cap. Backfills run serially: each request materializes its next instance only after the previous one reaches a terminal state. Choose oldest-first or newest-first order and stop-on-failure (default) or continue-on-failure. Cancelling an individual instance stops its remaining request. Normal scheduled instances have higher priority for the same workflow: an already-running instance is never preempted, but queued schedules run before the next backfill. Existing workflow concurrency policies continue to apply to normal runs. Workers consider at most 20 backfill requests per scan without discarding remaining work. The database cursor and created count survive Pod replacement. Execution history includes backfill requests and their progress; Cancel stops only future generation, leaving existing instances intact. Revoked owner permissions block requests. A repeated explicit confirmation intentionally creates a separate request. Review Cron frequency before confirming: a large second-level range can generate millions of jobs.

## Persistence, HA and version deletion

Configuration and state live in PostgreSQL: tenants, user assignments, projects, workflow/version snapshots, schedules/next occurrences, workflow/task instances, ownership bindings and audits. Existing alert rules and template versions already use the same database. No backend Pod volume or process-local queue is required. PostgreSQL itself must use durable storage and backups.

Workers coordinate through a transaction-scoped PostgreSQL advisory lock. Only one replica makes dispatch decisions at a time; other replicas remain HTTP-ready. A lost transaction cannot commit stale progress. Kubernetes CREATE and PostgreSQL are not atomic: deterministic attempt names and the task-instance annotation reconcile accepted external creates after a Pod crash. Schedule ID + UTC occurrence has a unique constraint. Startup migrations also acquire the dispatch lock to avoid rolling-upgrade DDL/worker deadlocks.

Template/workflow history offers **View**, **Restore**, and **Delete**. Restore switches the current pointer to the selected snapshot without creating a version. The preview explicitly shows the viewed version and protects it from deletion while open; the current version is always protected. Editing a historical snapshot allocates a new number beyond the persisted high-water mark, including deleted versions. Deleting a historical version physically removes its PostgreSQL row and YAML/parameter/snapshot content. Execution snapshots remain independent so existing runs and their evidence do not change. A workflow/project can be deleted only after its execution history is explicitly removed. History deletion cascades task history but retains Kubernetes jobs and ownership isolation. Schedule ownership is revalidated against the current user role, account status, namespace permissions and tenant before each trigger/dispatch; revoked owners block scheduling and stop active runs.

Human configuration mutations, restores/deletions, run actions and backfills are audited. Automatic triggers, dispatches, blocked schedules and workflow completion are also audited. Read-only polling is not audited. Passwords and request bodies are never included in configuration-action audit messages.

Operation Audit offers combined operator, operation, result and keyword filters. Operation tags use semantic colors (deletion red, termination orange, submission blue, configuration cyan, restore purple) and wrap long names without overlapping the result column. User management records `USER_CREATE`, `USER_UPDATE`, `USER_DELETE` and `USER_TENANT_CHANGE`; the resource is the target username. Tenant changes include the previous and new tenant names/IDs. These audits are committed with the user mutation in PostgreSQL; passwords, password hashes and tokens are not recorded. Workflow pages display the current tenant name and safely clear project data/selection when the last project is removed.

## Helm and operations

```yaml
workflows:
  enabled: true
  timeZone: Asia/Shanghai
  maxNodes: 50
  scheduler:
    enabled: true
    scanInterval: 5s
    maxActiveRuns: 20
    maxActiveTasks: 50
    maxCatchupRuns: 20
```

The frontend feature switch derives from backend availability and `workflows.enabled`. Workflow operations are not simulated in the standalone frontend mock demo. Multiple backend replicas must share the same PostgreSQL database and Kubernetes context. `/v1/workflows/scheduler` exposes the persisted scheduler heartbeat; `/metrics` adds workflow queue, active runs/tasks, failed tasks and schedule-lag gauges. History retention is manual in this release; there is no automatic data purging.

Before upgrading, back up PostgreSQL. Upgrades preserve existing user and project tenant assignments. To stop reconciliation without losing state, set `workflows.scheduler.enabled=false`; jobs already submitted to Kubernetes continue independently. Re-enable to recover persisted runs. Disabling the scheduler also pauses application of queued cancel actions; leave it enabled until requested cancellations finish. Do not run an older backend concurrently with the new scheduler during rollback.

[Deployment and upgrade instructions](DEPLOYMENT.md)
