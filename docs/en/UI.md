# UI tour

## Capacity and efficiency

Open **Capacity & efficiency** on the overview and select a time window and namespace. Review fixed and elastic pressure, then narrow the Spark workloads by owner, image or workflow. Pool and personal SQL data follow the time window only.

![Capacity and efficiency](../images/capacity-1440.png)

- Pressure is the higher allocated fraction of CPU and memory per minute, including system reservations and unschedulable capacity. Watch starts at 75% and high risk at 90%. Unknown virtual capacity leaves headroom blank.
- Trends sum running workloads each minute before calculating averages and observed peaks per interval. Minutes with missing metrics are excluded from usage. Short jobs can fall between samples.
- The table and CSV include the top 200 application roles by requested core-minutes. With full coverage, utilization is mean usage divided by mean request. Idle share is one minus utilization, floored at zero. CSV includes both resources and pool trends.
- Expand a role for its UID, image and sizing inputs. With at least 15 complete samples and no gaps in observed metrics, suggested requests add 25% to peak Pod CPU and 30% to peak Pod memory, rounding up to half cores and whole GiB. For constant counts, divide each buffered aggregate peak by the existing per-Pod request and round up the larger result. Test resizing separately from instance count changes. Check skew, GC, memory overhead and deadlines before changing a workload.
- Successful SQL requests are grouped by elapsed time below 10 seconds, 10 to under 60 seconds and at least 60 seconds. Queue time ends when the gateway starts processing. The engine chart correlates submissions with resource requests during observed engine intervals. It cannot measure individual statement consumption.

## Application operations

Choose a namespace and time range on the overview. Pending and failure cards open grouped states. History cards also carry the time bounds and include archived instances. Reset filters for all authorized namespaces. Preview a batch before killing or deleting jobs and inspect each result. Reselect any application recreated under the same name.

Start with the overview to inspect live resources and historical submission/failure totals, then filter applications by namespace, owner and state.

![Operations overview](../images/overview-1440.png)

![SparkApplication list](../images/applications-1440.png)

Open application details for Driver/Executor resources and selectable historical ranges. Persisted Executor logs support time filtering and ascending/descending order.

Driver logs support latest/range queries, previous/next line windows and Loki time filtering.

![Resource details](../images/detail-1440.png)

![Executor logs](../images/executor-logs-1440.png)

![Driver log ranges](../images/driver-log-range-1440.png)

Administrators submit YAML after server-side validation and inspect the normalized manifest before creating an application.

![YAML submission](../images/submit-1440.png)

## Workflows and scheduling

Projects organize workflows and tasks. Drag task ports to build dependencies and configure typed parameter defaults, including logical-time expressions.

![Project organization](../images/workflow-projects-1440.png)

![Workflow task editor](../images/workflow-editor-1440.png)

Configure second-level Cron using dropdowns or a custom expression. Preview executions within the validity window; use project-scoped histories to inspect workflow and task instances.

![Cron schedule builder](../images/workflow-schedule-1440.png)

![Execution history](../images/workflow-history-1440.png)

Backfill previews show the first 50 occurrences. Choose forward/reverse order and a failure policy, then confirm the entire range for durable serial execution.

![Backfill configuration](../images/workflow-backfill-1440.png)

## Object storage

Create empty directories as drafts; they become persistent only when a file is written beneath them. Search matches files and folder names across the current directory without descending into subdirectories. See [object-storage setup and permissions](OBJECT-STORAGE.md).

![Draft folder](../images/object-storage-draft-folder-1440.png)

![Prefix search](../images/object-storage-search-1440.png)

## Templates, alerts and governance

Reuse parameterized YAML templates and manage their versions. Diagnostic rules match observed or custom failure codes; alert evidence links back to application diagnostics.

![Template library](../images/templates-1440.png)

![Template parameter editor](../images/template-editor-1440.png)

![Alert center](../images/alerts-1440.png)

![Diagnostic rule](../images/diagnostic-rule-1440.png)

Filter audit records by operator, operation, result and keyword.

![Operation audit](../images/audit-1440.png)

Manage accounts, namespace permissions and tenant assignments from User management.

![User management](../images/users-1440.png)

Return to the [English README](../../README.md).
