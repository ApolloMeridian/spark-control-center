# SQL 工作台

[返回首页](../../README.zh-CN.md) · [运行查询](#run) · [查询历史](#history) · [脚本版本](#scripts) · [快照对比](#snapshots) · [授权](#grants) · [部署](#setup) · [运维权限表](#maintenance)

工作台通过专用 Kyuubi 会话执行 Spark SQL，使用 Polaris 管理 Iceberg 表。找不到左侧入口时，先确认对象存储和 SQL 模块已启用，再检查所在租户的 SQL 查询权限。能进入工作台的用户还需要具体数据对象的授权。

<a id="run"></a>
## 运行第一条查询

先运行 `SELECT 1 AS result` 检查执行链路。要读取业务表，在左侧「元数据」展开目录和命名空间，单击表名查看字段。拖动侧栏边缘可以调整宽度，搜索框只在已加载的对象中查找。

下面的示例按地区汇总一天的订单。请把示例中的表名和列名替换为你有权读取的对象。将表拖到编辑器即可插入完整名称，也可以右键表名生成查询或 DML 模板。

```sql
SELECT region, COUNT(*) AS orders,
       SUM(amount) AS revenue,
       ROUND(AVG(amount), 2) AS avg_order
FROM polaris.analytics.orders
WHERE order_date = DATE '2026-12-15'
GROUP BY region
ORDER BY revenue DESC;
```

![订单汇总工作表、元数据、执行分析与结果](../images/sql-workspace-1440.png)

**有选区时只运行选区，清除选区后运行全文。** 点击「运行查询」或按 `Ctrl+Enter`，macOS 使用 `⌘+Enter`。多条语句按顺序执行。某条失败时，后续语句停止，已经提交的变更仍会保留。

| 操作 | 对执行的影响 |
| --- | --- |
| 在同一张工作表继续执行 | 会话存活期间，`USE`、临时视图和允许的设置可跨提交复用。同一张表同时只能运行一次提交。 |
| 点击 `+` | 打开独立工作表，最多 12 张。新会话需要自行设置命名空间和临时视图。 |
| 重置会话 | 清除当前工作表的会话状态，保留编辑器文本。空闲 5 分钟后、执行失败或其他窗口更改会话后，如提示会话失效，请重置并重新执行初始化语句。 |
| 关闭工作表 | 释放空闲会话。需要长期保留的 SQL 请先保存为脚本。 |

默认 Catalog 为 `polaris` 时，`analytics.orders` 和 `polaris.analytics.orders` 指同一张表。含连字符的名称要逐段引用，例如 `` polaris.`analytics-prod`.orders ``。读取 `polaris.analytics.orders.files`、`.snapshots` 或 `.history` 需要基表的 `read` 和 `metadataRead` 权限。

### 判断查询为什么慢

上图的查询先排队 **1.0 秒**，出队后用时 **9.0 秒**，其中 **6.3 秒** 花在 Kyuubi 执行阶段。这个阶段占比最高时，可以先看引擎日志。

| 查看位置 | 怎么解读 |
| --- | --- |
| 排队和会话 | 排队时间在出队前。首次运行可能要启动引擎，比较同一工作表再次运行的耗时，判断是否受冷启动影响。 |
| Kyuubi 执行与保存结果 | 前者反映引擎执行等待，后者反映写入结果页的耗时。脚本可逐条检查。出队后总耗时不含排队时间。 |
| 共享引擎申请量 | 按采样区间与查询的重叠时长估算核秒、GiB·秒，同时查看采样覆盖时长和 Executor 峰值。并发语句可能重复计算同一批资源，不能直接相加计费。 |

资源栏没有数据时，检查 `overview.capacity.sqlEngineNamespace` 和全量资源池采样配置。短查询可能在首次采样前结束。运行中可展开「Spark 操作日志」查看脱敏日志。

### 查看和导出结果

默认只筛选和排序当前页。多页结果符合条件时，点击「加载全部已保存结果进行筛选排序」，最多加载 100 页、10,000 行和 16 MiB。任何一项达到限制都不能再加载更多。筛选只检查可见列。点击单元格查看完整值，勾选多行可复制为 TSV。**下载 CSV 包含原始已保存结果，页面筛选不会改变下载内容。** 这些操作都不会让 Spark 重跑查询。

<a id="history"></a>
## 找回一次执行

在「查询历史」按关键字、状态、语句类型和时间筛选，展开一行查看原始 SQL。打开历史结果可以复查当时保存的数据，载入编辑器则创建一张新工作表，只有再次运行才会重新查询。

![同一张表的查询历史，展开第一条查看原文，第二条结果已过期](../images/sql-history-1440.png)

- 结果默认保留 1 小时，原文和执行历史默认保留 30 天。结果过期后仍能查看保留期内的 SQL，分页和 CSV 已不可用。
- 状态请求失败时工作台按 2、5、10 秒间隔重试。点击「重新连接」沿用原执行 ID。写操作失联时先核对历史，避免重复写入。

<a id="scripts"></a>
## 保存和回溯脚本

工作表草稿保存在当前浏览器中。点击「脚本」保存到当前租户下的个人脚本库。选择已有脚本的「新版本」，把当前工作表另存为该脚本的下一版。

<img src="../images/sql-versions-1440.png" width="480" alt="脚本版本历史中展开 v2，v3 为当前版本">

在「版本历史」中，**打开** 会把该版本复制到新工作表，**恢复** 切换当前版本，**删除** 永久移除历史版本。当前版本无法单独删除。恢复 v2 后，若以前最高版本为 v3，再保存会生成 v4。复制到[工作流 SQL 节点](WORKFLOWS.md#sql-tasks)的内容独立保存，后续脚本修改不会自动同步。

<a id="snapshots"></a>
## 对比 Iceberg 快照

选中表，点击「查看表详情」并切换至「快照与引用」。先在较早的快照上设为对比基准，再查看其他快照相对基准的行数、文件数和字节数变化。缺失的统计项不能当成零。

<img src="../images/sql-snapshots-1440.png" width="580" alt="以 daily_close 为基准，比较 main 快照的行数、文件数和字节数">

在快照旁生成时间旅行、标签、分支、挑选快照或回滚 SQL。**生成语句只会写入编辑器。** 执行前核对目标表、快照 ID 和影响范围。具体授权与限制见[运维权限表](#maintenance)。

<a id="grants"></a>
## 对象授权与审计

### 只给分析人员开放一张表

1. 具备 `sqlManage` 权限时，打开「表授权」，选择账号并核对括号里的租户。
2. 选择「表」，输入 `polaris.analytics.orders`，选择「只读分析」。展开「高级权限」核对实际勾选项。只允许查询当前数据时，移除读取历史快照的权限。
3. 如果同名重建的表需要重新授权，勾选「绑定当前对象 UUID」，再点击「保存授权」。

![为 Morgan 配置 orders 表的只读权限并绑定当前 UUID](../images/sql-grants-1440.png)

还要检查命名空间和目录层级的授权。仅从表级授权中移除某项权限，用户仍可能从更大范围的授权中获得它。

### 作用范围与审计记录

可在 catalog、命名空间、表和视图层级授权，支持只读分析、数据读写、表运维治理、目录全权管理四种预设。命名空间授权适用于其直接包含的对象，嵌套命名空间单独授权。新增表和视图授权默认按名称匹配，可按需要绑定当前 UUID。已有 UUID 绑定继续生效。对查询涉及的对象，Driver 在每次执行时校验实际身份。查询视图需要具备视图和实际读取对象的权限。

旧的 `write` 授权继续允许追加。覆盖、行更新、行删除、合并、注销和清除底层数据分别授权。使用 `DROP TABLE ... PURGE` 前，需要在 Polaris 启用对应能力，并给服务账号授予所需权限。普通 `DROP TABLE` 注销目录记录并保留底层数据。

网关为用户和租户签发语句授权，Driver 验证签名并检查解析后的关联对象。操作审计包含提交、逐条语句结果、取消、授权、撤权以及结果下载。SQL 原文保存在查询历史中。

语句审计包含实际目标、权限作用域、语句指纹和 Kyuubi 操作 ID。执行前失败的语句显示失败阶段和原因。脚本结束时汇总总语句数、已尝试数、引擎已接受数和跳过数。可从审计 API 的 `sqlDetails` 获取结构化字段。

从 `1.6.0-patch` 升级时，保持 PostgreSQL 与 Polaris 配置一致可沿用授权和已有结果的过期时间。从正式版 `1.6.0` 升级时，需要在管理目录中重新授权。

### 执行与确认规则

在「目录操作」选择对象类型和操作。例如新建命名空间时，输入完整名称 `polaris.test-ns2`，点击「插入 SQL 到编辑器」。核对生成的 `CREATE NAMESPACE` 语句后再执行。

- `INSERT OVERWRITE` 使用 Spark 动态分区覆盖。对分区表，只替换输入数据涉及的分区。对非分区表，仍可覆盖全表。每次覆盖均需确认。
- `previewOrphanFiles` 允许预览。实际删除需要开启 `sql.policy.enableOrphanFiles`、具备 `deleteOrphanFiles` 权限并确认风险。
- 网关在脚本排队前检查每条语句的语法和能力范围，实际执行时重新校验表身份和权限。执行错误会中止后续语句，已提交的更改保留。
- 目录表单和元数据侧栏可以将 DDL 或运维脚本放入编辑器。查询历史支持关键词、状态、类型、时间筛选和载入编辑器。SQL 管理员可以查看同租户历史，结果数据仍由提交者按当前授权访问。
- 运行中可展开「Spark 操作日志」查看当前语句的脱敏日志。失败时也会自动采集。摘录最多 32 KiB，保留最近的日志和异常上下文。

<a id="setup"></a>
## 管理员部署指南

使用专用 Kyuubi REST 服务、Spark 3.5 Driver Guard 扩展和 Polaris 1.6。保留原有 JDBC 客户端的独立连接。设置 `kyuubi.engine.single.spark.session=false`，Kyuubi 会话空闲超时应大于 5 分钟。

对接 [API](REFERENCE.md) 时，`worksheetId` 为 UUID，`worksheetRevision` 首次或重置后为空字符串，之后传最近一次被接受的查询 ID。省略 `worksheetId` 时每次提交均使用新会话。

### 配置 Spark Control Center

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

### 安装独立的 Kyuubi 实例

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

<a id="maintenance"></a>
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
