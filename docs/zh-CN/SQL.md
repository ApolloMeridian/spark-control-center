# SQL 工作台

Spark Control Center 通过认证的 Kyuubi REST 服务和加载 Driver Guard 的 Spark 3.5 执行 SQL，使用 Polaris 1.6 管理 Iceberg 目录。为控制台部署独立的 Kyuubi 服务。现有 JDBC 客户端可以继续使用原实例。

## 1.8.0 工作表与执行分析

每张工作表独占一个 Kyuubi 会话。请设置 `kyuubi.engine.single.spark.session=false`，Kyuubi 的会话空闲超时建议大于 5 分钟。`USE`、临时视图和允许的会话设置可跨提交生效。同一工作表同时只能运行一次提交，仍受原有并发限制。关闭或重置空闲工作表会释放会话，空闲 5 分钟后会话过期。会话过期、执行失败导致会话失效，或其他浏览器窗口已改变会话时，工作台会阻止继续提交。请先重置会话，重新设置命名空间并重建临时视图。工作台以 `worksheetRevision` 校验最近一次提交，首次执行或重置后传空字符串。API 新增可选 UUID 字段 `worksheetId`，省略时保留每次提交创建新会话的行为。

查询完成后可查看排队、建立或复用会话、引擎执行、保存结果等耗时。脚本共用会话，各语句单独展示引擎与结果耗时。资源成本按引擎每分钟申请量乘以和执行区间重叠的秒数估算，单位为核秒和 GiB·秒。请同时查看采样覆盖时长。并发查询共享资源，不能将多条记录累加用于计费。配置 `overview.capacity.sqlEngineNamespace` 并启用全量资源池采样后才有数据，短查询可能没有采样。

结果表支持本页筛选排序、选择显示列、复制所选行和单元格详情。可按需加载全部已保存的结果页，上限为 100 页、10,000 行、16 MiB。排序筛选只读缓存结果，不重新提交 SQL。CSV 下载仍包含原始已保存结果。

在「快照与引用」选择对比基准，检查行数、文件数和字节数差异。快照 ID 保留原始精度。时间旅行、创建标签或分支、拣选和回滚都生成 SQL，复核后在工作表执行，继续经过权限校验和风险确认。

在「脚本」将工作表保存为已有脚本的新版本。回溯只移动当前版本指针，删除历史版本会清除数据库记录，当前版本不可单独删除。版本号始终向后递增。升级时已有脚本成为 v1，按租户和用户隔离。

## 配置 Spark Control Center

启用 `objectStorage` 和 `sql`。在 `sql.results` 中填写现有对象存储连接、存储桶和目录前缀。Chart 检查存储桶是否属于该连接，并要求 S3 支持条件写入。S3 凭证和 GCS Workload Identity 由对象存储插件管理。

查询结果写入 `<prefix>pages/<结果 ID>/`。拥有相应对象存储权限的用户可以浏览、预览和下载结果页，也可以复制到有写权限的位置。结果页由服务写入和删除。`artifacts/`、`staging/` 及其他目录使用普通对象存储 ACL。只向负责发布的运维身份授予运行时 JAR 的写权限。

通过 `sql.catalog.credentialsSecret` 引用保存 Polaris 客户端 ID 和密钥的 Secret。网关和 Driver 使用同一服务账号、角色、Realm、仓库和 REST 地址。网关复用 PostgreSQL 配置以及对象存储插件的签名 Secret。

| Helm 配置 | 默认值 | 用途 |
| --- | --- | --- |
| `sql.limits.resultTTL` | `1h` | 按语句完成时间计算结果有效期，支持 `30s`、`10m`、`4h`、`1d`。 |
| `sql.catalog.name` | `polaris` | Spark catalog 名称，与专用 Kyuubi 的 `spark.sql.defaultCatalog` 和 `spark.sql.catalog.<名称>` 一致。 |
| `sql.replicaCount` | `1` | 可滚动更新的 SQL 网关副本数。 |
| `sql.limits.workers` / `perUserConcurrency` / `metadataConcurrency` | `4` / `3` / `16` | 全局查询、单用户查询、单副本元数据请求的并发上限。 |
| `sql.history.retention` | `30d` | 保留执行历史、SQL 原文及脱敏后的操作日志。 |
| `sql.audit.retention` | `90d` | 保留 SQL 操作审计。 |

每天按 24 小时计算。到期后结果页和 CSV 下载立即失效。网关通过对象存储服务在后台删除结果页，失败时重试。请让 SQL 网关和对象存储服务持续运行，直至清理完成。

## 安装独立的 Kyuubi 实例

发布包包含基于 Apache Kyuubi 1.11.1 的 Helm Chart，修复了容器 `args` 的模板。使用[独立部署示例](../../charts/kyuubi/examples/values-spark-console.yaml)，填写镜像、Polaris 和存储地址，在 `kyuubi-scc` 中准备所引用的 Secret。启用后，Chart 会创建 `kyuubi` ServiceAccount 和命名空间级 RBAC。Kyuubi REST 服务应只对控制台 SQL 网关开放。引擎命名空间应独立于普通 SparkApplication 的提交范围。

可直接使用发布附件 `spark-console-sql-guard-1.8.0.jar`，跳过提取步骤。若只有 SQL 镜像，可从镜像提取同一文件。

```bash
guard_container=$(docker create spark-control-center-sql:1.8.0)
docker cp "${guard_container}:/app/sql-guard.jar" ./spark-console-sql-guard-1.8.0.jar
docker rm "${guard_container}"
```

上传至 Driver 可读取的位置。

```bash
mc cp ./spark-console-sql-guard-1.8.0.jar \
  minio/example-bucket/spark-console-sql/artifacts/
```

将同一份 JAR 放入 Kyuubi 镜像的 `/opt/kyuubi/jars/`，供 `ConsoleKyuubiAuth` 加载。将 `spark.jars` 改成上传位置对应的 S3A URI。Driver 需要读取此 JAR，并通过 Secret 获得 Polaris 凭证和引擎签名密钥。使用 GCS 时，staging 需要对应的 Hadoop GCS Connector 和 Workload Identity。

```bash
helm upgrade --install kyuubi-scc ./kyuubi-0.1.0-scc.1.8.0.tgz \
  --namespace kyuubi-scc --create-namespace \
  -f kyuubi-values.yaml
```

将 `sql.kyuubi.url` 指向专用 REST 服务。示例创建的服务地址为 `kyuubi-scc-rest.kyuubi-scc.svc.cluster.local:10099`。生产配置应使用 TLS。隔离的 HTTP 测试环境需要显式启用 `sql.tls.allowHTTP: true`。

## 执行 SQL 与管理授权

查询使用同一个 Polaris catalog。`analytics.orders` 和 `polaris.analytics.orders` 指向同一张表。对含连字符的标识符逐段引用，例如 `` polaris.`analytics-prod`.orders ``。一份脚本在同一个 Kyuubi 会话中顺序执行，`USE` 和会话临时视图对后续语句生效。执行失败后停止后续语句，已完成的变更保留。

编辑器有选区时，「运行查询」和 `Ctrl+Enter`（macOS 为 `⌘+Enter`）执行选区内容。选区为空时执行全文。Iceberg 的 `files`、`snapshots`、`history` 等元数据表可以通过 `polaris.namespace.table.files` 这样的名称读取，需要基表的 `read` 和 `metadataRead` 权限。

可在 catalog、命名空间、表和视图层级授权，支持只读分析、数据读写、表运维治理、目录全权管理四种预设。命名空间授权适用于其直接包含的对象，嵌套命名空间单独授权。新增表和视图授权默认按名称匹配，可按需要绑定当前 UUID。已有 UUID 绑定继续生效。对查询涉及的对象，Driver 在每次执行时校验实际身份。查询视图需要具备视图和实际读取对象的权限。

旧的 `write` 授权继续允许追加。覆盖、行更新、行删除、合并、注销和清除底层数据分别授权。使用 `DROP TABLE ... PURGE` 前，需要在 Polaris 启用对应能力，并给服务账号授予所需权限。普通 `DROP TABLE` 注销目录记录并保留底层数据。

网关为用户和租户签发语句授权，Driver 验证签名并检查解析后的关联对象。操作审计包含提交、逐条语句结果、取消、授权、撤权以及结果下载。SQL 原文保存在查询历史中。

语句审计包含实际目标、权限作用域、语句指纹和 Kyuubi 操作 ID。执行前失败的语句显示失败阶段和原因。脚本结束时汇总总语句数、已尝试数、引擎已接受数和跳过数。可从审计 API 的 `sqlDetails` 获取结构化字段。

从 `1.6.0-patch` 升级时，保持 PostgreSQL 与 Polaris 配置一致可沿用授权和已有结果的过期时间。从正式版 `1.6.0` 升级时，需要在管理目录中重新授权。

### 恢复查询与保护草稿

查询状态请求暂时失败时，工作台按 2、5、10 秒间隔重试。手动重连沿用原执行 ID，不会再次提交 SQL。若无法恢复，请先核对查询历史，再决定是否重跑写入语句。关闭有修改的工作表前会提示确认。浏览器无法保存草稿时，请先复制 SQL 或保存为脚本。

## 升级到 1.7.0

- 同时部署 SQL 网关和 Driver Guard v7，再重启专用 Kyuubi 的 Spark 引擎。网关以一次签名握手验证当前会话、Catalog 和执行配置。
- `INSERT OVERWRITE` 使用 Spark 动态分区覆盖。对分区表，只替换输入数据涉及的分区。对非分区表，仍可覆盖全表。每次覆盖均需确认。
- `previewOrphanFiles` 允许预览。实际删除需要开启 `sql.policy.enableOrphanFiles`、具备 `deleteOrphanFiles` 权限并确认风险。
- 网关在脚本排队前检查每条语句的语法和能力范围，实际执行时重新校验表身份和权限。执行错误会中止后续语句，已提交的更改保留。
- 目录表单和元数据侧栏可以将 DDL 或运维脚本放入编辑器。查询历史支持关键词、状态、类型、时间筛选和载入编辑器。SQL 管理员可以查看同租户历史，结果数据仍由提交者按当前授权访问。

- 运行中可展开「Spark 操作日志」查看当前语句的脱敏日志。失败时也会自动采集。摘录最多 32 KiB，保留最近的日志和异常上下文。

## Iceberg 运维 SQL 与权限

目标组合为 Spark 3.5.9 和 Iceberg 1.10.2（Spark 3.5、Scala 2.12 Runtime）。每次提交最多 20 条语句，SQL 文本最多 32 KiB，JSON 请求体最多 64 KiB。单条语句最多引用 32 个输入关系，展开视图和临时视图后最多校验 64 项访问权限。持久对象名需要与 Polaris 精确匹配大小写。支持 ASCII 字母、数字、下划线和逐段反引号引用的连字符，且首字符须为字母或下划线。CTE 和会话临时视图的别名按 Spark 默认大小写不敏感规则处理。

以下操作映射到控制台授权。Polaris 还会独立校验网关和 Driver 共用的服务身份。运行 SQL 的用户只通过控制台申请权限。

| SQL 操作 | 控制台权限 | 约束 |
| --- | --- | --- |
| `SELECT`、`EXPLAIN SELECT`、`DESCRIBE QUERY SELECT` | 输入表或视图 `read` | 视图还校验实际读取对象。`SHOW SYSTEM FUNCTIONS` 仅列系统函数。 |
| `SHOW CREATE TABLE`、`DESCRIBE TABLE`、`SHOW TBLPROPERTIES` | 对象 `metadataRead` | Iceberg 元数据表还需要基表 `read`。 |
| `CREATE TABLE`、CTAS、创建视图和命名空间 | 父级 `create`，输入关系 `read` | 指定受管 Iceberg 表。创建时支持格式 v1、v2、v3。 |
| `CREATE OR REPLACE TABLE`、`REPLACE TABLE` | 父级 `create`，已有表 `overwrite` 和 `metadataWrite`，输入关系 `read` | 替换已有表需要确认。Driver 会绑定事务中的表 UUID。 |
| `INSERT INTO`、`INSERT OVERWRITE` | 表 `write` 或 `overwrite`，输入关系 `read` | 支持 Iceberg 隐藏分区，也可为恒等分区列指定静态值。Spark 会校验实际分区规范。 |
| `UPDATE`、`DELETE`、`MERGE`、`TRUNCATE TABLE` | 表 `update`、`deleteRows`、`merge`、`deleteRows` | 子查询和 MERGE 源关系需要 `read`。TRUNCATE 清空当前快照，保留表结构和历史。 |
| 改列、修改表属性、添加／删除／替换分区字段、写入排序、设置／删除标识字段 | 表 `metadataWrite` | 修改快照保留属性还需 `expireSnapshots`。 |
| `ALTER VIEW ... AS` 和 `SET/UNSET TBLPROPERTIES` | 视图 `metadataWrite`，定义引用关系 `read` | 可编辑的视图属性为 `comment`。 |
| `COMMENT ON TABLE`、`COMMENT ON NAMESPACE` | 对象 `metadataWrite` | `IS NULL` 清除备注。 |
| `REFRESH TABLE` | 对象 `metadataRead` | 刷新当前引擎的目录对象。 |
| 重命名表或视图 | 源对象 `metadataWrite`，目标命名空间 `create` | 目标名称必须空闲。 |
| `DROP TABLE`、`DROP TABLE ... PURGE`、删除视图或空命名空间 | 对象 `delete` 或表 `purge` | PURGE 需要 Polaris 提供对应能力。 |
| `rewrite_data_files`、`rewrite_position_delete_files` | 表 `rewriteDataFiles` | 支持 `where` 和校验过的 `options`，数据文件重写还支持 `strategy` 和 `sort_order`。 |
| `CALL polaris.system.rewrite_manifests('db.tbl')` | 表 `rewriteManifests` | 支持 `use_caching` 和 `spec_id`。 |
| `CALL polaris.system.expire_snapshots(table => 'db.tbl')` | 表 `expireSnapshots` | 自动设置 `stream_results => true`，需要风险确认。 |
| `remove_orphan_files(table => 'db.tbl', dry_run => true)` | 表 `previewOrphanFiles` | 自动设置 `prefix_listing => true`，通过 Iceberg FileIO 预览候选文件。 |
| `remove_orphan_files(table => 'db.tbl', dry_run => false, prefix_listing => true)` | 表 `deleteOrphanFiles` | 使用 Iceberg 默认安全年龄与受管表自身的位置。 |
| `VERSION AS OF`、`TIMESTAMP AS OF`、查询 `table.branch_name` | 表 `read` + `snapshotRead` | 接受快照 ID、分支或标签名、字面量时间。 |
| `ancestors_of` | 表 `snapshotRead` | 查看指定或当前快照的祖先。 |
| `CREATE/REPLACE/DROP BRANCH` 或 `TAG` | 表 `referenceManage` | 更改 `main` 还需 `snapshotManage`。 |
| 向 `table.branch_name` 写入 | 表 `branchWrite` + 该写入动作 | Driver 验证分支已存在且属于绑定的表。 |
| `fast_forward`、`rollback_to_snapshot`、`rollback_to_timestamp`、`set_current_snapshot`、`cherrypick_snapshot`、`publish_changes` | 表 `snapshotManage` | 继续遵循 Iceberg 的快照祖先、操作类型和 WAP 约束。 |

过程需要带命名空间的表名和经校验的字面量参数。孤儿文件清理通过 Iceberg FileIO 列举受管表路径，可使用 Polaris 下发的存储凭证。清理范围受表 UUID、表位置及平台存储权限约束。委派方式与现有表授权相同，支持在目录、命名空间或具体表授予这些动作。升级时，仅为仍保留完整初始授权的 Helm 管理员一次性添加新权限。

`expire_snapshots` 和 `remove_orphan_files` 接受时间戳、ISO 时间戳字符串，以及 `older_than => current_timestamp() - INTERVAL 4 DAYS` 这样的命名参数。网关按实际经过时间计算并转换为 UTC 时间戳。实际删除孤儿文件要求截止时间至少早于当前时间 72 小时。

审计记录 Iceberg 操作、请求的分支／标签或快照、受管表 UUID、操作者、执行结果与耗时。`engineSucceeded` 可以区分操作已经完成但结果页保存失败的情况。快照切换过程在返回前后快照 ID 时，服务端将这些 ID 一并保存到 `sqlDetails.outcome`，结果页到期后仍可查询审计。

提交错误按语法错误（400）、平台限制（422）、缺少授权（403）、需要确认风险（409）和解析器不可用或内部失败（503）区分。解析器能提供行列号时，编辑器会标出出错位置。API 通过 `acknowledgedRisks` 接收 `语句序号:风险类型:资源` 格式的确认值。已确认的风险写入 SQL 审计。错误响应省略 SQL 原文和上游堆栈。

同一脚本内可用 `SET` 调整 Shuffle、AQE、时区、ANSI、Iceberg 写入配置和 WAP。字节类参数支持 `128m`、`64MB` 等 Spark 单位，并保留原有数值限制。平台设置允许重复声明动态分区覆盖，分支写入还需要 `branchWrite`。参数名区分大小写，设置在当前工作表会话内生效，重置或过期后失效。

在元数据侧栏打开表，可查看格式、当前快照和可用的记录数。点击「查看快照」后，按时间倒序每页读取 50 条。元数据接口还提供 Schema、分区和排序演进。三个接口均要求 `metadataRead` 并校验表身份。`sql.limits.metadataBytes` 默认将 Polaris 响应限制为 32 MiB，控制台的接口响应上限为 512 KiB。凭据相关属性值会被脱敏。

### 仍由平台管理的操作

- 关闭隐式 Schema Evolution。普通 MERGE 保持 `merge` 权限。加列先用有 `metadataWrite` 授权的 `ALTER TABLE`，再执行 MERGE。
- `CREATE TABLE LIKE` 采用经过检查的 `SHOW CREATE TABLE` 输出并修改目标表名。Iceberg V2 表的 `ANALYZE TABLE` 保持关闭，可查询 `.files`、`.partitions` 做运维统计。二者不会写入 Spark 优化器统计。
- Spark 3.5 可用 CTE 配合 `ROW_NUMBER()` 和外层 `WHERE` 实现窗口查询过滤。Iceberg 1.10.2 的快照过期过程没有 `dry_run`，清单重写没有 `sort_by`，其 Spark 3.5 适配器无法通过 SQL 保存 Iceberg v3 的列默认值。
- 格式版本可单调升级，需要 `metadataWrite` 与风险确认。表路径、凭证属性、外部 UDF 和平台配置由运维管理员管理。外部数据导入、注册或迁移、共享底层文件的表克隆，以及 CDC 视图使用独立流程。

上游参考 [Iceberg 1.10.2 DDL](https://iceberg.apache.org/docs/1.10.2/spark-ddl/)、[Spark 写入](https://iceberg.apache.org/docs/1.10.2/spark-writes/)、[Spark 运维过程](https://iceberg.apache.org/docs/1.10.2/spark-procedures/)和 [Polaris 1.6.0](https://polaris.apache.org/releases/1.6.0/)。
