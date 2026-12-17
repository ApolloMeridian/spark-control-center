# SQL workspace

Spark Control Center uses an authenticated Kyuubi REST service, Spark 3.5 with the Driver Guard extension, and a Polaris 1.6 catalog. Use the dedicated service endpoint for the console and keep existing JDBC clients on their own Kyuubi instance.

## Worksheets and execution diagnostics in 1.8.0

Each browser worksheet uses its own Kyuubi session. Set `kyuubi.engine.single.spark.session=false` and keep the Kyuubi session idle timeout above five minutes. A session can retain `USE`, temporary views and allowed settings across submissions. A worksheet runs one submission at a time. Existing concurrency limits still apply. Closing or resetting an idle worksheet releases its session. Idle sessions expire after five minutes. A failed execution can invalidate session state. The workspace sends the last accepted query ID as `worksheetRevision`, or an empty string after reset and on the first run. If the session expires or another window changes it, reset the session and restore the namespace and temporary views before continuing. The REST API accepts an optional `worksheetId` UUID. Omitting it preserves the original one-session-per-request behavior.

After execution, inspect queue delay, session startup or reuse, Kyuubi wait time and result storage time. A script shares one session and reports engine and result times per statement. The resource panel multiplies each sampled engine request by its overlap with the execution interval. Check the sample coverage in seconds. Overlapping statements share the same resources. Do not add their estimates for billing. Set `overview.capacity.sqlEngineNamespace` and enable full pool sampling to collect data. A short query may finish before its first sample.

Filter and sort the current page, show selected columns, copy selected rows as TSV or open a cell. Loading all stored pages is optional and stops at 100 pages, 10,000 rows or 16 MiB. Sorting and filtering use saved pages without resubmitting SQL. CSV downloads still cover the original stored result.

In **Snapshots and references**, pick a baseline and compare row counts, file counts and bytes. IDs retain their original precision. Generate SQL for time travel, tag or branch creation, cherry-pick and rollback. Review and execute the SQL in the editor. Normal grant checks and risk prompts apply.

In **Scripts**, save the current worksheet as a new version of an existing script. Restore moves its current pointer. Deleting a historical version removes the stored copy. The active version cannot be deleted individually. New versions always use the next sequence number. Existing scripts become v1 on upgrade. Each user owns a private library per tenant.

## Configure Spark Control Center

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

## Install a dedicated Kyuubi instance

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

## Execute SQL and delegate access

Queries use one configured Polaris catalog. Both `analytics.orders` and `polaris.analytics.orders` resolve to the same table. Quote identifiers such as `` polaris.`analytics-prod`.orders `` one segment at a time. Scripts run sequentially in one Kyuubi session. `USE` and local temporary views remain available until the script ends. A failing statement stops the following statements. Completed mutations remain committed.

Run query and `Ctrl+Enter` (`⌘+Enter` on macOS) execute the editor selection when present. With an empty selection, they execute the full editor contents. Iceberg metadata tables such as `files`, `snapshots`, and `history` use names like `polaris.namespace.table.files` and require both `read` and `metadataRead` on the base table.

Grant access at the catalog, namespace, table, or view level. Namespace grants apply to objects in that namespace. Assign nested namespaces individually. Select Reader, Editor, Maintainer, or Owner and adjust individual privileges as needed. New table and view grants match the name by default. The UUID option binds the current object, and existing UUID-pinned grants keep their bindings. The Driver checks each execution against the resolved object identity. View queries require access to the view and the objects it reads.

The legacy `write` action continues to grant append. Grant overwrite, row update, row delete, merge, catalog removal, and purge separately. For `DROP TABLE ... PURGE`, also enable the operation in Polaris and authorize the service principal to purge. Use ordinary `DROP TABLE` to remove the catalog entry while retaining data.

The gateway signs statement authorization for the requesting user and tenant. The Driver validates the signature and matches resolved catalog relations to granted object identities. Query submissions, per-statement outcomes, cancellations, grants, revocations, and downloads appear in the operation audit. SQL text stays in query history.

Statement audit events include the target, authorization scope, statement fingerprint, and Kyuubi operation ID. A statement that fails before execution records its phase and reason. A script's terminal event reports total, attempted, engine-accepted, and skipped statements. The audit API exposes these structured fields under `sqlDetails`.

Managed grants and recorded expiry times from `1.6.0-patch` carry forward using the same PostgreSQL database and Polaris configuration. For upgrades from the original `1.6.0`, regrant access to the new managed catalog.

### Recover a query or draft

Transient status failures retry after 2, 5 and 10 seconds. Manual reconnect uses the existing execution ID without resubmitting SQL. Check history before repeating a write if status remains unavailable. Closing a modified worksheet prompts for confirmation. If browser draft storage fails, copy the SQL or save it as a script.

## Upgrade to 1.7.0

- Deploy the SQL gateway and Driver Guard v7 together and restart the dedicated Kyuubi engines. A single signed handshake verifies the session, catalog, and execution settings.
- `INSERT OVERWRITE` uses Spark's dynamic partition overwrite mode. On partitioned tables it replaces the partitions present in the input. Whole-table overwrite remains possible on unpartitioned tables. Every overwrite requires confirmation.
- Orphan previews are available with the `previewOrphanFiles` grant. Physical deletion requires `sql.policy.enableOrphanFiles`, the `deleteOrphanFiles` grant, and confirmation.
- Before queuing a script, the gateway checks the syntax and allowed operations of each statement. During execution it rechecks table identity and permissions. A failure stops subsequent statements and preserves committed changes.
- The catalog form and sidebar generate DDL and maintenance SQL in the editor. History supports keyword, state, operation type, and time filters. SQL managers can review their tenant's history. Result data remains subject to the submitting user's current grants.

- Expand **Spark operation log** on a running statement to start fetching its redacted Kyuubi log. A failed run also captures a bounded excerpt automatically. Excerpts preserve recent lines and error context within a 32 KiB budget.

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
