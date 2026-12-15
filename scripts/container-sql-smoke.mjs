import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";

const { version } = JSON.parse(readFileSync("package.json", "utf8"));
const image = "spark-control-center-sql:" + (process.env.QA_VERSION || version);
function inspect(sql) {
  const classpath = process.env.SQL_GUARD_CLASSPATH;
  const command = classpath ? process.env.SQL_GUARD_JAVA || "java" : "docker";
  const args = classpath ? ["-Xmx256m", "-cp", classpath] : [
    "run", "--rm", "--network", "none", "--hostname", "sql-parser",
    "--add-host", "sql-parser:127.0.0.1", "--memory", "512m", "--entrypoint", "java",
    image, "-Xmx256m", "-cp", "/app/sql-guard.jar:/app/lib/*",
  ];
  const check = () => spawnSync(command, [
    ...args, "org.sparkconsole.SqlGuard", "--check", sql,
  ], { encoding: "utf8", timeout: 60000 });
  let result = check();
  // --check only parses the input. Retry a Docker timeout once, never a parser rejection.
  if (!classpath && result.error?.code === "ETIMEDOUT") {
    console.warn("SQL Guard container timed out. Retrying this parser check once.");
    result = check();
  }
  assert.ifError(result.error);
  assert.equal(result.signal, null, "SQL Guard process terminated by signal");
  assert.ok(result.status === 0 || result.status === 1, result.stderr);
  if (result.status === 1) {
    assert.doesNotMatch(result.stderr, /Exception in thread "main" \S*Error\b/);
    assert.match(result.stderr, /org\.sparkconsole\.SqlGuard\.inspect/, "SQL Guard failed before parsing");
  }
  return result;
}
const good = inspect(`
  WITH filtered AS (SELECT id FROM polaris.events.purchases WHERE amount > 10)
  SELECT f.id, count(*) AS matching FROM filtered f
  JOIN polaris.analytics.customers c ON c.id = f.id
  WHERE EXISTS (SELECT 1 FROM polaris.events.audit a WHERE a.id = f.id)
  GROUP BY f.id`);
assert.equal(good.status, 0, good.stderr);
assert.deepEqual(good.stdout.trim().split(/\r?\n/), [
  "query", "table\tread\tpolaris.analytics.customers", "table\tread\tpolaris.events.audit", "table\tread\tpolaris.events.purchases", "statement\tSelect",
]);
const append = inspect("INSERT INTO polaris.events.purchases SELECT id FROM polaris.analytics.customers");
assert.equal(append.status, 0, append.stderr);
assert.deepEqual(append.stdout.trim().split(/\r?\n/), ["command", "table\twrite\tpolaris.events.purchases", "table\tread\tpolaris.analytics.customers", "statement\tInsertIntoStatement"]);
for (const [sql, expected] of [
  ["SELECT * FROM events.purchases", "query\ntable\tread\tpolaris.events.purchases\nstatement\tSelect"],
  ["SELECT * FROM range(10)", "query\nstatement\tSelect"],
  ["SELECT file_path FROM polaris.events.purchases.files", "query\nmetadataTable\tread\tpolaris.events.purchases.files\nstatement\tSelect"],
  ["SELECT snapshot_id FROM events.purchases.snapshots", "query\nmetadataTable\tread\tpolaris.events.purchases.snapshots\nstatement\tSelect"],
  ["SHOW CREATE TABLE events.purchases", "metadata\ntable\tmetadataRead\tpolaris.events.purchases\nstatement\tShowCreateTable"],
  ["INSERT OVERWRITE TABLE polaris.events.purchases SELECT 1", "command\ntable\toverwrite\tpolaris.events.purchases\nstatement\tInsertIntoStatement\nrisk\toverwrite\tpolaris.events.purchases"],
  ["INSERT OVERWRITE TABLE polaris.events.purchases PARTITION (day='2026-11-26') SELECT 1", "command\ntable\toverwrite\tpolaris.events.purchases\nstatement\tInsertIntoStatement\nrisk\toverwrite\tpolaris.events.purchases"],
  ["DROP TABLE polaris.events.purchases PURGE", "command\ntable\tpurge\tpolaris.events.purchases\nstatement\tDropTable\nrisk\tpurge\tpolaris.events.purchases"],
  ["TRUNCATE TABLE polaris.events.purchases", "command\ntable\tdeleteRows\tpolaris.events.purchases\nstatement\tTruncateTable\nrisk\tdelete-all\tpolaris.events.purchases"],
  ["DELETE FROM polaris.events.purchases", "command\ntable\tdeleteRows\tpolaris.events.purchases\nstatement\tDeleteFromTable\nrisk\tdelete-all\tpolaris.events.purchases"],
  ["UPDATE polaris.events.purchases SET id=1", "command\ntable\tupdate\tpolaris.events.purchases\nstatement\tUpdateTable\nrisk\tupdate-all\tpolaris.events.purchases"],
  ["SELECT * FROM Events.Purchases", "query\ntable\tread\tpolaris.Events.Purchases\nstatement\tSelect"],
  ["SET spark.sql.shuffle.partitions=8", "metadata\nstatement\tSetCommand\noperation\tset_session\nreference\tsetting\tspark.sql.shuffle.partitions"],
  ["SET spark.sql.sources.partitionOverwriteMode=dynamic", "metadata\nstatement\tSetCommand\noperation\tset_session\nreference\tsetting\tspark.sql.sources.partitionOverwriteMode"],
  ["SET spark.sql.files.maxPartitionBytes=128m", "metadata\nstatement\tSetCommand\noperation\tset_session\nreference\tsetting\tspark.sql.files.maxPartitionBytes"],
  ["SET spark.sql.autoBroadcastJoinThreshold=64MB", "metadata\nstatement\tSetCommand\noperation\tset_session\nreference\tsetting\tspark.sql.autoBroadcastJoinThreshold"],
  ["SELECT id % 2 FROM range(10) GROUP BY id % 2 HAVING count(*) > 2", "query\nstatement\tSelect"],
  ...["ROLLUP(id)", "CUBE(id)", "id GROUPING SETS ((id), ())"].map((clause) => [
    `SELECT id, GROUPING(id), COUNT(*) FROM polaris.events.purchases GROUP BY ${clause}`,
    "query\ntable\tread\tpolaris.events.purchases\nstatement\tSelect",
  ]),
  ["SELECT '${test}'", "query\nstatement\tSelect"],
  ["CREATE TABLE polaris.events.purchases (id INT) USING iceberg TBLPROPERTIES ('format-version'='3','write.parquet.compression-level'='3')",
    "command\nnamespace\tcreate\tpolaris.events\nstatement\tCreateTable\ntarget\ttable\tpolaris.events.purchases"],
  ["ALTER TABLE polaris.events.purchases SET TBLPROPERTIES ('format-version'='3')",
    "command\ntable\tmetadataWrite\tpolaris.events.purchases\nstatement\tSetTableProperties\nrisk\tformat-upgrade\tpolaris.events.purchases"],
  ["COMMENT ON TABLE events.purchases IS 'Audit fixture'", "command\ntable\tmetadataWrite\tpolaris.events.purchases\nstatement\tCommentOnTable"],
  ["REFRESH TABLE events.purchases", "command\ntable\tmetadataRead\tpolaris.events.purchases\nstatement\tRefreshTable"],
  ["ALTER VIEW polaris.events.v SET TBLPROPERTIES ('comment'='Orders')",
    "command\nview\tmetadataWrite\tpolaris.events.v\nstatement\tSetViewProperties"],
  ["ALTER TABLE polaris.events.purchases SET TBLPROPERTIES ('history.expire.max-snapshot-age-ms'='86400000')",
    "command\ntable\texpireSnapshots\tpolaris.events.purchases\ntable\tmetadataWrite\tpolaris.events.purchases\nstatement\tSetTableProperties"],
  ["ALTER TABLE polaris.events.purchases ADD PARTITION FIELD bucket(16, id)",
    "command\ntable\tmetadataWrite\tpolaris.events.purchases\nstatement\tAddPartitionField"],
  ["ALTER TABLE polaris.events.purchases WRITE ORDERED BY id",
    "command\ntable\tmetadataWrite\tpolaris.events.purchases\nstatement\tSetWriteDistributionAndOrdering"],
  ["CALL polaris.system.rewrite_manifests('events.purchases')",
    "metadata\ntable\trewriteManifests\tpolaris.events.purchases\nstatement\tCallStatement\noperation\trewrite_manifests"],
  ["CALL polaris.system.rewrite_data_files('events.purchases')",
    "metadata\ntable\trewriteDataFiles\tpolaris.events.purchases\nstatement\tCallStatement\noperation\trewrite_data_files"],
  ["CALL polaris.system.rewrite_data_files(table=>'events.purchases',strategy=>'binpack',options=>map('target-file-size-bytes','134217728'))",
    "metadata\ntable\trewriteDataFiles\tpolaris.events.purchases\nstatement\tCallStatement\noperation\trewrite_data_files\nreference\ttarget_file_size_bytes\t134217728"],
  ["CALL polaris.system.rewrite_position_delete_files(table=>'events.purchases',options=>map('rewrite-all','true'))",
    "metadata\ntable\trewriteDataFiles\tpolaris.events.purchases\nstatement\tCallStatement\noperation\trewrite_position_delete_files\nreference\trewrite_all\ttrue"],
  ["CALL polaris.system.expire_snapshots(table => 'events.purchases', stream_results => true, retain_last => 2)",
    "metadata\ntable\texpireSnapshots\tpolaris.events.purchases\nstatement\tCallStatement\noperation\texpire_snapshots\nrisk\texpire\tpolaris.events.purchases"],
  ["CALL polaris.system.remove_orphan_files(table => 'events.purchases', dry_run => true, prefix_listing => true)",
    "metadata\ntable\tpreviewOrphanFiles\tpolaris.events.purchases\nstatement\tCallStatement\noperation\tremove_orphan_files"],
  ["CALL polaris.system.remove_orphan_files(table => 'events.purchases', dry_run => false, prefix_listing => true)",
    "metadata\ntable\tdeleteOrphanFiles\tpolaris.events.purchases\nstatement\tCallStatement\noperation\tremove_orphan_files\nrisk\torphan-clean\tpolaris.events.purchases"],
  ["ALTER TABLE events.purchases CREATE TAG baseline RETAIN 30 DAYS",
    "command\ntable\treferenceManage\tpolaris.events.purchases\nstatement\tCreateOrReplaceTag\noperation\tcreate_tag\nreference\tref\tbaseline\nreference\tretentionMs\t2592000000"],
  ["ALTER TABLE events.purchases REPLACE BRANCH main AS OF VERSION 123",
    "command\ntable\treferenceManage\tpolaris.events.purchases\ntable\tsnapshotManage\tpolaris.events.purchases\nstatement\tCreateOrReplaceBranch\noperation\treplace_branch\nreference\tref\tmain\nreference\tsnapshotId\t123\nrisk\tsnapshot-change\tpolaris.events.purchases"],
  ["SELECT * FROM events.purchases VERSION AS OF 123",
    "query\ntable\tread\tpolaris.events.purchases\ntable\tsnapshotRead\tpolaris.events.purchases\nstatement\tSelect\noperation\ttime_travel\nreference\tversion\t123"],
  ["SELECT * FROM polaris.events.purchases.branch_recovery",
    "query\nbranchTable\tread\tpolaris.events.purchases.branch_recovery\nstatement\tSelect\nreference\tbranch\trecovery"],
  ["INSERT INTO polaris.events.purchases.branch_recovery SELECT 1",
    "command\nbranchTable\twrite\tpolaris.events.purchases.branch_recovery\nstatement\tInsertIntoStatement\nreference\tbranch\trecovery"],
  ["CALL polaris.system.fast_forward('events.purchases', 'main', 'recovery')",
    "metadata\ntable\tsnapshotManage\tpolaris.events.purchases\nstatement\tCallStatement\noperation\tfast_forward\nreference\tbranch\tmain\nreference\tto\trecovery\nrisk\tsnapshot-change\tpolaris.events.purchases"],
  ["DESCRIBE QUERY SELECT * FROM events.purchases", "metadata\ntable\tread\tpolaris.events.purchases\nstatement\tDescribeQueryCommand"],
  ["SHOW SYSTEM FUNCTIONS", "metadata\nstatement\tShowFunctions"],
  ["WITH CTE AS (SELECT 1) SELECT * FROM cte", "query\nstatement\tSelect"],
  ["WITH source AS (SELECT id FROM polaris.analytics.customers) INSERT INTO polaris.events.purchases SELECT id FROM source",
    "command\ntable\twrite\tpolaris.events.purchases\ntable\tread\tpolaris.analytics.customers\nstatement\tInsertIntoStatement"],
  ["CREATE NAMESPACE IF NOT EXISTS polaris.analytics", "command\ncatalog\tcreate\tpolaris\nstatement\tCreateNamespace\ntarget\tnamespace\tpolaris.analytics"],
  ["CREATE TABLE polaris.`with-dashes`.items (id INT) USING iceberg COMMENT 'comment' TBLPROPERTIES ('format-version'='2')",
    "command\nnamespace\tcreate\tpolaris.with-dashes\nstatement\tCreateTable\ntarget\ttable\tpolaris.with-dashes.items"],
  ["CREATE OR REPLACE TABLE polaris.events.purchases USING iceberg AS SELECT 1 AS id",
    "command\nnamespace\tcreate\tpolaris.events\nstatement\tReplaceTableAsSelect\ntarget\treplaceOrCreate\tpolaris.events.purchases\nrisk\treplace-table\tpolaris.events.purchases"],
]) {
  const parsed = inspect(sql);
  assert.equal(parsed.status, 0, parsed.stderr);
  assert.equal(parsed.stdout.trim().replaceAll("\r\n", "\n"), expected);
}
for (const [sql, wanted, action] of [
  ["CALL polaris.system.remove_orphan_files(table => 'events.purchases', dry_run => true)", "prefix_listing => true", "previewOrphanFiles"],
  ["CALL polaris.system.expire_snapshots('events.purchases')", "stream_results => true", "expireSnapshots"],
  ["CALL polaris.system.expire_snapshots(table=>'events.purchases', older_than=>TIMESTAMP '2026-01-01 12:00:00')", "stream_results => true", "expireSnapshots"],
  ["/* 测试 🧪 */ CALL `polaris`.system.remove_orphan_files(table=>'`events-ns`.`sales-table`', older_than=>current_timestamp() - INTERVAL 4 DAYS, dry_run=>false)", "older_than => TIMESTAMP", "deleteOrphanFiles"],
  ["CALL polaris.system.remove_orphan_files(table=>'events.purchases', older_than=>'2026-01-01 12:00:00', dry_run=>true)", "older_than => TIMESTAMP", "previewOrphanFiles"],
  ["CALL polaris.system.expire_snapshots(table=>'events.purchases', older_than=>current_timestamp() - INTERVAL 7 DAYS)", "older_than => TIMESTAMP", "expireSnapshots"],
]) {
  const parsed = inspect(sql);
  assert.equal(parsed.status, 0, parsed.stderr);
  const rewrite = parsed.stdout.split(/\r?\n/).find((line) => line.startsWith("rewrite\t"));
  assert(rewrite, parsed.stdout);
  const effective = Buffer.from(rewrite.split("\t")[1], "base64").toString();
  assert(effective.includes(wanted), effective);
  const rechecked = inspect(effective);
  assert.equal(rechecked.status, 0, rechecked.stderr);
  assert(rechecked.stdout.includes(`table\t${action}\t`), rechecked.stdout);
  assert(!rechecked.stdout.includes("rewrite\t"), rechecked.stdout);
}
for (const sql of [
  "SELECT * FROM parquet.`s3a://example/private/`",
  "DELETE FROM polaris.events.purchases.files",
  "TRUNCATE TABLE spark_catalog.events.purchases",
  "SELECT * FROM polaris.events.purchases TIMESTAMP AS OF current_timestamp()",
  "DROP TABLE polaris.events.purchases.branch_audit",
  "MERGE WITH SCHEMA EVOLUTION INTO polaris.events.purchases t USING events.new_rows s ON t.id=s.id WHEN MATCHED THEN UPDATE SET *",
  "CREATE OR REPLACE TABLE polaris.events.purchases USING parquet AS SELECT 1 AS id",
  "ALTER TABLE polaris.events.purchases UNSET TBLPROPERTIES ('format-version')",
  "ALTER TABLE polaris.events.purchases ADD COLUMN test INT DEFAULT 1",
  "ALTER TABLE polaris.events.purchases ADD COLUMN test STRING DEFAULT reflect('java.lang.System', 'getenv', 'PATH')",
  "CALL polaris.system.remove_orphan_files(table => 'events.purchases', dry_run => false, prefix_listing => true, location => 's3://other')",
  "CALL polaris.system.remove_orphan_files(table=>'events.purchases', older_than=>current_timestamp() - INTERVAL 71 HOURS, dry_run=>false)",
  "CALL polaris.system.remove_orphan_files(table=>'events.purchases', older_than=>current_timestamp() - INTERVAL 4 DAYS + INTERVAL 3 DAYS, dry_run=>false)",
  "CALL polaris.system.remove_orphan_files(table=>'events.purchases', older_than=>'2026-99-01 00:00:00')",
  "CALL polaris.system.fast_forward('events.purchases', 'main')",
  "CALL polaris.system.rewrite_data_files(table=>'events.purchases',options=>map('rewrite-all', upper('true')))",
  "CALL polaris.system.expire_snapshots(table => 'events.purchases', stream_results => false)",
  "CALL polaris.system.register_table('events.purchases')",
  "ANALYZE TABLE polaris.events.purchases COMPUTE STATISTICS",
  "DROP TABLE polaris.events.purchases.files PURGE",
  "SELECT reflect('java.lang.System', 'getenv', 'PATH')",
  "SELECT * FROM spark_catalog.events.purchases",
  "CREATE TABLE polaris.events.purchases (id INT) USING iceberg LOCATION 's3a://example/private/'",
  "ALTER TABLE polaris.events.purchases SET TBLPROPERTIES ('write.data.path'='s3a://example/private/')",
  "SELECT 1; DROP TABLE polaris.events.purchases",
  "INSERT INTO events.purchases PARTITION (day) VALUES (1, '2026-11-26')",
  "SET spark.sql.shuffle.partitions=9999",
  "SET spark.sql.files.maxPartitionBytes=2048MB",
  "SET spark.sql.autoBroadcastJoinThreshold=1g",
  "SET spark.sql.files.openCostInBytes=9223372036854775807gb",
  "SET spark.sql.sources.partitionOverwriteMode=static",
  "SET spark.sql.catalog.polaris.uri",
  "RESET",
]) assert.notEqual(inspect(sql).status, 0, "Unexpectedly accepted: " + sql);
console.log("PASS: packaged Spark parser classifies read, metadata, DDL, and write permissions.");
