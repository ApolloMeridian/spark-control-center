# SQL workspace

[Home](../../README.md) · [Run SQL](#run) · [History](#history) · [Script versions](#scripts) · [Snapshots](#snapshots) · [Grants](#grants) · [Setup](#setup) · [Maintenance privileges](#maintenance)

The workspace runs Spark SQL through a dedicated Kyuubi service and uses Polaris to manage Iceberg tables. If the menu is missing, check that object storage and SQL are enabled and that the tenant allows SQL queries. Access to each data object requires a separate grant.

<a id="run"></a>
## Run your first query

Run `SELECT 1 AS result` to check the execution path. In **Metadata**, expand a catalog and namespace, then select a table to inspect its columns. Drag the sidebar edge to resize it. Search covers loaded objects only.

The example below groups one day of orders by region. Substitute a table and columns you can read. Drag a table into the editor to insert its qualified name or right-click it to generate a query or DML template.

```sql
SELECT region, COUNT(*) AS orders,
       SUM(amount) AS revenue,
       ROUND(AVG(amount), 2) AS avg_order
FROM polaris.analytics.orders
WHERE order_date = DATE '2026-12-15'
GROUP BY region
ORDER BY revenue DESC;
```

![Regional orders worksheet with metadata, execution diagnostics and results](../images/sql-workspace-1440.png)

**A selection runs on its own. Clear the selection to run the entire worksheet.** Click **Run query** or press `Ctrl+Enter` (`⌘+Enter` on macOS). Statements execute in order. A failure stops subsequent statements and preserves committed changes.

| Action | Session behavior |
| --- | --- |
| Keep using a worksheet | `USE`, temporary views and permitted settings survive across submissions while the session is active. A worksheet accepts one submission at a time. |
| Click `+` | Open an independent worksheet, up to 12. Set up its namespace and temporary views separately. |
| Reset session | Clear session state and keep the editor text. After five idle minutes, a failure or a change in another window, reset a stale session and repeat your initialization statements. |
| Close a worksheet | Release its idle session. Save SQL you want to keep as a script first. |

With `polaris` as the default catalog, `analytics.orders` and `polaris.analytics.orders` refer to the same table. Quote hyphenated names one segment at a time, for example `` polaris.`analytics-prod`.orders ``. Reading `polaris.analytics.orders.files`, `.snapshots` or `.history` requires `read` and `metadataRead` on the base table.

### Diagnose slow queries

In the example above, the query waited **1.0 s** in the queue and took **9.0 s** after that. Kyuubi accounted for **6.3 s** of those 9 seconds. Start with the engine logs when this stage dominates.

| Panel | Interpretation |
| --- | --- |
| Queue and session | Compare a first run with another run in the same worksheet to separate queue delay from a cold engine startup. |
| Kyuubi execution and result storage | Compare the engine wait with time spent writing pages. Inspect individual script statements. Total after queue excludes the queue delay. |
| Shared engine requests | Core-seconds and GiB-seconds use overlapping sample intervals. Check sample coverage and peak executors. Concurrent queries can count the same resources, so adding estimates would overstate billable usage. |

If the resource panel is empty, check `overview.capacity.sqlEngineNamespace` and full pool sampling. A short query can finish before the first sample. Expand **Spark operation log** during execution for redacted messages.

### Inspect and export results

Sorting and filtering initially cover the current page. On eligible multi-page results, choose **Filter and sort all saved rows** to load up to 100 pages, 10,000 rows and 16 MiB. All three limits apply. Filtering searches the visible columns. Click a cell to inspect its value or select rows to copy as TSV. **Download CSV exports the original stored result, regardless of the grid filter.** None of these actions rerun Spark.

<a id="history"></a>
## Recover a query

In **History**, filter by keyword, state, statement type and time. Expand a row to see the original SQL. **Open** retrieves the stored result. **Load into editor** opens a new worksheet and waits for you to run it.

![Expanded query text and a second execution whose saved result has expired](../images/sql-history-1440.png)

- Results expire after one hour by default. The query text and history remain available for 30 days by default. Expired results have no pagination or CSV download.
- Status checks retry after 2, 5 and 10 seconds. **Reconnect** uses the existing execution ID. Check history before repeating a write after a lost connection.

<a id="scripts"></a>
## Save and restore scripts

Drafts live in this browser. Open **Scripts** to save a worksheet to your private library in the current tenant. Choose **New version** on an existing script to save your current worksheet as its next version.

<img src="../images/sql-versions-1440.png" width="480" alt="Version 2 expanded in the script library while version 3 remains current">

Under **Versions**, **Open** copies the saved text to a new worksheet, **Restore** switches the active version, and **Delete** permanently removes an older version. The active version cannot be deleted individually. Restoring v2 when the highest issued version was v3 makes the next save v4. A [workflow SQL task](WORKFLOWS.md#sql-tasks) holds a separate copy, so later edits do not change the task.

<a id="snapshots"></a>
## Compare Iceberg snapshots

Select a table, choose **Inspect table** and open **Snapshots and references**. Use **Compare from** on an earlier snapshot. Check changes in rows, files and bytes against that baseline. Missing statistics indicate unknown values.

<img src="../images/sql-snapshots-1440.png" width="580" alt="Changes in rows, files and bytes for main relative to daily_close">

Generate SQL for time travel, tags, branches, cherry-picks or rollback. **Generating SQL only inserts text into the editor.** Review the table, snapshot ID and intended changes before execution. See the [maintenance privileges](#maintenance) below.

<a id="grants"></a>
## Object grants and audit

### Give an analyst access to one table

1. With `sqlManage` permission, open **Table grants**. Select the user and verify the tenant in parentheses.
2. Choose **Table**, enter `polaris.analytics.orders` and select **Reader**. Expand **Advanced privileges** to check the actual actions. Remove **Read historical snapshots** if access should only cover the current data.
3. Select **Pin to the current object UUID** if a replacement table with the same name should require a new grant. Click **Save grant**.

![Reader grant for Morgan on the orders table, pinned to its UUID](../images/sql-grants-1440.png)

Check broader namespace and catalog grants too. Removing a privilege from a single table grant does not remove a privilege granted at a broader scope.

### Scopes and audit records

Grant access at the catalog, namespace, table, or view level. Namespace grants apply to objects in that namespace. Assign nested namespaces individually. Select Reader, Editor, Maintainer, or Owner and adjust individual privileges as needed. New table and view grants match the name by default. The UUID option binds the current object, and existing UUID-pinned grants keep their bindings. The Driver checks each execution against the resolved object identity. View queries require access to the view and the objects it reads.

The legacy `write` action continues to grant append. Grant overwrite, row update, row delete, merge, catalog removal, and purge separately. For `DROP TABLE ... PURGE`, also enable the operation in Polaris and authorize the service principal to purge. Use ordinary `DROP TABLE` to remove the catalog entry while retaining data.

The gateway signs statement authorization for the requesting user and tenant. The Driver validates the signature and matches resolved catalog relations to granted object identities. Query submissions, per-statement outcomes, cancellations, grants, revocations, and downloads appear in the operation audit. SQL text stays in query history.

Statement audit events include the target, authorization scope, statement fingerprint, and Kyuubi operation ID. A statement that fails before execution records its phase and reason. A script's terminal event reports total, attempted, engine-accepted, and skipped statements. The audit API exposes these structured fields under `sqlDetails`.

Managed grants and recorded expiry times from `1.6.0-patch` carry forward using the same PostgreSQL database and Polaris configuration. For upgrades from the original `1.6.0`, regrant access to the new managed catalog.

### Execution and confirmation rules

In **Catalog changes**, choose the object type and action. For example, to create the namespace `polaris.test-ns2`, enter the full name, then click **Insert SQL into editor**. Review the generated `CREATE NAMESPACE` statement and run it separately.

- `INSERT OVERWRITE` uses Spark's dynamic partition overwrite mode. On partitioned tables it replaces the partitions present in the input. Whole-table overwrite remains possible on unpartitioned tables. Every overwrite requires confirmation.
- Orphan previews are available with the `previewOrphanFiles` grant. Physical deletion requires `sql.policy.enableOrphanFiles`, the `deleteOrphanFiles` grant, and confirmation.
- Before queuing a script, the gateway checks the syntax and allowed operations of each statement. During execution it rechecks table identity and permissions. A failure stops subsequent statements and preserves committed changes.
- The catalog form and sidebar generate DDL and maintenance SQL in the editor. History supports keyword, state, operation type, and time filters. SQL managers can review their tenant's history. Result data remains subject to the submitting user's current grants.
- Expand **Spark operation log** on a running statement to start fetching its redacted Kyuubi log. A failed run also captures a bounded excerpt automatically. Excerpts preserve recent lines and error context within a 32 KiB budget.

<a id="setup"></a>
## Administrator setup

Use a dedicated authenticated Kyuubi REST service, Spark 3.5 with Driver Guard and Polaris 1.6. Keep existing JDBC clients on their own endpoint. Set `kyuubi.engine.single.spark.session=false` and keep the Kyuubi session idle timeout above five minutes.

For [API clients](REFERENCE.md), supply a UUID as `worksheetId`. Send an empty `worksheetRevision` on first use or after reset, then the most recently accepted query ID. Omit `worksheetId` for a fresh session per request.

### Configure Spark Control Center

Enable `objectStorage` and `sql`. Set `sql.results.connection`, `bucket`, and `prefix` to an existing object-storage connection, bucket, and directory. The chart validates the bucket association and requires S3 conditional writes. The storage service retains its S3 credentials or GCS Workload Identity.

The SQL gateway writes pages under `<prefix>pages/<result ID>/`. Console users with storage prefix privileges can browse the directory, preview or download pages, and copy pages to locations where they have write access. The service manages result pages. The regular storage ACL applies to `artifacts/`, `staging/`, and other directories. Grant write access to runtime JARs only to release operators.

Set `sql.catalog.credentialsSecret` to a Secret with the scoped Polaris client ID and secret. Use the same principal, role, realm, warehouse, and REST URI in the gateway and Driver. The gateway shares PostgreSQL and the signing Secret with the core console and object-storage plugin.

| Helm value | Default | Effect |
| --- | --- | --- |
| `sql.limits.resultTTL` | `1h` | Each statement's result expires after completion. Use durations such as `30s`, `10m`, `4h`, or `1d`. |
| `sql.catalog.name` | `polaris` | Spark catalog alias. Match `spark.sql.defaultCatalog` and `spark.sql.catalog.<name>` in dedicated Kyuubi. |
| `sql.replicaCount` | `1` | SQL gateway replicas with rolling updates. |
| `sql.limits.workers` / `perUserConcurrency` / `metadataConcurrency` | `4` / `3` / `16` | Concurrent runs cluster-wide, runs per user, and metadata requests per replica. |
| `sql.history.retention` | `30d` | Run history, original SQL, and redacted operation logs. |
| `sql.audit.retention` | `90d` | SQL audit entries. |

Each day is 24 hours. Expired SQL links stop serving pages and CSV immediately. The gateway removes expired pages in the background through the storage service and retries failed deletes. Keep the SQL gateway and storage service running until their pending cleanup has finished.

### Install a dedicated Kyuubi instance

The release includes an Apache Kyuubi 1.11.1 chart with the container `args` template fixed. Use [the dedicated values example](../../charts/kyuubi/examples/values-spark-console.yaml), change its image, catalog and bucket endpoints, and create its referenced Secrets in `kyuubi-scc`. The chart creates the `kyuubi` service account and namespaced RBAC when enabled. Restrict Kyuubi REST ingress to the console gateway. Keep the engine namespace outside generic SparkApplication submission scope.

Use the release asset `spark-console-sql-guard-1.8.0.jar` directly. If only the SQL image is available, extract the same file with these commands.

```bash
guard_container=$(docker create spark-control-center-sql:1.8.0)
docker cp "${guard_container}:/app/sql-guard.jar" ./spark-console-sql-guard-1.8.0.jar
docker rm "${guard_container}"
```

Upload the JAR to a location the Driver can read.

```bash
mc cp ./spark-console-sql-guard-1.8.0.jar \
  minio/example-bucket/spark-console-sql/artifacts/
```

Bake the same JAR into `/opt/kyuubi/jars/` in your Kyuubi image for `ConsoleKyuubiAuth`. Set `spark.jars` to the uploaded JAR's S3A URI. The Driver must have access to the JAR, the scoped Polaris Secret, and the engine signing Secret. Use the corresponding Hadoop GCS connector and workload identity for GCS staging.

```bash
helm upgrade --install kyuubi-scc ./kyuubi-0.1.0-scc.1.8.0.tgz \
  --namespace kyuubi-scc --create-namespace \
  -f kyuubi-values.yaml
```

Set `sql.kyuubi.url` to your dedicated REST address. The default Service in this example is `kyuubi-scc-rest.kyuubi-scc.svc.cluster.local:10099`. Production configurations should use TLS. When testing HTTP on an isolated network, explicitly set `sql.tls.allowHTTP: true`.

<a id="maintenance"></a>
## Iceberg maintenance SQL and permissions

The target is Spark 3.5.9 and Iceberg 1.10.2 (Spark 3.5, Scala 2.12 runtime). Each submission accepts up to 20 statements, 32 KiB of SQL, and a 64 KiB JSON body. Each statement accepts up to 32 input relations and 64 access checks after expanding views. Persistent names match Polaris exactly, including case. Names use ASCII letters, digits and underscores, start with a letter or underscore, and accept hyphens in backtick-quoted segments. CTE and session temporary view aliases are case-insensitive.

The following actions are Spark Control Center grants. Polaris independently authorizes the scoped workload principal used by the gateway and Driver.

| SQL operation | Console permission | Notes |
| --- | --- | --- |
| `SELECT`, `EXPLAIN SELECT`, `DESCRIBE QUERY SELECT` | Source relation `read` | Views also require access to their dependencies. `SHOW SYSTEM FUNCTIONS` lists built-ins. |
| `SHOW CREATE TABLE`, `DESCRIBE TABLE`, `SHOW TBLPROPERTIES` | Object `metadataRead` | Iceberg metadata relations also require base-table `read`. |
| `CREATE TABLE`, CTAS, create view or namespace | Parent `create` and source `read` | Use managed Iceberg tables. Table creation supports formats v1, v2, and v3. |
| `CREATE OR REPLACE TABLE`, `REPLACE TABLE` | Parent `create`, existing table `overwrite` and `metadataWrite`, and source `read` | Replacing an existing table requires confirmation. The Driver checks the UUID in the staged transaction. |
| `INSERT INTO`, `INSERT OVERWRITE` | Table `write` or `overwrite` and source `read` | Use hidden Iceberg partitioning or specify static values for identity partition columns. Spark validates the partition spec. |
| `UPDATE`, `DELETE`, `MERGE`, `TRUNCATE TABLE` | Table `update`, `deleteRows`, `merge`, `deleteRows` | Subqueries and MERGE source tables require `read`. TRUNCATE removes current rows and preserves the table and its history. |
| Column or property changes, partition-field evolution, write ordering, identifier fields | Table `metadataWrite` | Editing snapshot retention also requires `expireSnapshots`. |
| `ALTER VIEW ... AS` and `SET/UNSET TBLPROPERTIES` | View `metadataWrite` and source `read` | The editable view property is `comment`. |
| `COMMENT ON TABLE`, `COMMENT ON NAMESPACE` | Object `metadataWrite` | `IS NULL` clears the comment. |
| `REFRESH TABLE` | Object `metadataRead` | Refreshes the current engine's catalog entry. |
| Rename table or view | Source `metadataWrite` and destination namespace `create` | The destination name must be unoccupied. |
| Drop table, purge, drop view or empty namespace | Object `delete` or table `purge` | Polaris must support the purge operation. |
| `rewrite_data_files`, `rewrite_position_delete_files` | Table `rewriteDataFiles` | Accepts `where` and validated `options`. Data-file rewriting also accepts `strategy` and `sort_order`. |
| `CALL polaris.system.rewrite_manifests('db.tbl')` | Table `rewriteManifests` | Accepts `use_caching` and `spec_id`. |
| `CALL polaris.system.expire_snapshots(table => 'db.tbl')` | Table `expireSnapshots` | The gateway defaults `stream_results` to true. Requires confirmation. |
| `remove_orphan_files(table => 'db.tbl', dry_run => true)` | Table `previewOrphanFiles` | The gateway defaults `prefix_listing` to true and reports candidates through Iceberg FileIO. |
| `remove_orphan_files(table => 'db.tbl', dry_run => false, prefix_listing => true)` | Table `deleteOrphanFiles` | Uses the Iceberg default age threshold and the managed table's location. |
| `VERSION AS OF`, `TIMESTAMP AS OF`, read `table.branch_name` | Table `read` and `snapshotRead` | Accepts a snapshot ID, branch or tag, or literal timestamp. |
| `ancestors_of` | Table `snapshotRead` | Lists ancestors of the specified or current snapshot. |
| `CREATE/REPLACE/DROP BRANCH` or `TAG` | Table `referenceManage` | Changes to `main` also require `snapshotManage`. |
| Write to `table.branch_name` | Table `branchWrite` and the respective write action | The Driver checks that the branch exists on the authorized table. |
| `fast_forward`, `rollback_to_snapshot`, `rollback_to_timestamp`, `set_current_snapshot`, `cherrypick_snapshot`, `publish_changes` | Table `snapshotManage` | Iceberg still enforces ancestry, operation type and WAP rules. |

Procedure arguments use validated literals and a table qualified with its namespace. Orphan cleanup lists the managed table location through Iceberg FileIO and can use Polaris-vended credentials. The scope is bound to the table UUID, location and storage permissions. Delegate actions at the catalog, namespace or table level. On upgrade, Helm bootstrap administrators who still have the full original grant receive the new actions once.

`expire_snapshots` and `remove_orphan_files` accept a timestamp, an ISO timestamp string, or a named cutoff such as `older_than => current_timestamp() - INTERVAL 4 DAYS`. Relative cutoffs use elapsed time and are resolved to UTC literals by the gateway. Physical orphan deletion requires a cutoff at least 72 hours old.

Audit records include the Iceberg operation, requested references or snapshots, target table UUID, actor, outcome and duration. `engineSucceeded` distinguishes completed operations from result-page storage failures. When snapshot control procedures return the previous and updated snapshot IDs, the console preserves those IDs in `sqlDetails.outcome` after the result pages expire.

Submission errors distinguish syntax (400), platform capability (422), authorization (403), required risk confirmation (409) and parser failure or unavailability (503). The editor marks syntax errors using the reported line and column when available. The API accepts the listed risks through `acknowledgedRisks`, using `statement:kind:resource` values. Confirmed risks are recorded in the SQL audit. These responses omit SQL text and upstream stack traces.

Within a script, `SET` supports shuffle, AQE, time zone, ANSI, Iceberg write settings, and WAP. Byte-valued settings accept Spark suffixes such as `128m` and `64MB` within their configured bounds. You can restate dynamic partition overwrite. WAP branch writes require `branchWrite`. Settings use exact key names and apply to the worksheet session until reset or expiry.

Open a table in the metadata sidebar to view its format, current snapshot and available record count. **Show snapshots** loads 50 snapshots per page in reverse chronological order. The metadata API also exposes schema, partition and sort evolution. All three endpoints require `metadataRead` and check table identity. `sql.limits.metadataBytes` limits the Polaris response to 32 MiB by default. API responses are capped at 512 KiB. Credential-related property values are redacted.

### Platform-managed operations

- Implicit schema evolution is disabled. Use `ALTER TABLE` under `metadataWrite` before a regular MERGE under `merge`.
- For `CREATE TABLE LIKE`, review `SHOW CREATE TABLE` output and edit the target. `ANALYZE TABLE` is unavailable for managed Iceberg V2 tables. Query `.files` or `.partitions` for operational statistics. These queries leave Spark optimizer statistics unchanged.
- In Spark 3.5, use a CTE with `ROW_NUMBER()` and an outer `WHERE` to filter a window result. Iceberg 1.10.2 exposes no `dry_run` argument on `expire_snapshots` and no `sort_by` argument on `rewrite_manifests`. Its Spark 3.5 adapter cannot persist Iceberg v3 column defaults through SQL.
- Format upgrades require `metadataWrite` and confirmation. Platform operators manage storage locations, credential properties, and external UDFs. Use a dedicated process for external import, registration, migration, clones that share source files, and CDC views.

See the upstream [Iceberg 1.10.2 DDL](https://iceberg.apache.org/docs/1.10.2/spark-ddl/), [writes](https://iceberg.apache.org/docs/1.10.2/spark-writes/), [maintenance procedures](https://iceberg.apache.org/docs/1.10.2/spark-procedures/) and [Polaris 1.6.0](https://polaris.apache.org/releases/1.6.0/) documentation.
