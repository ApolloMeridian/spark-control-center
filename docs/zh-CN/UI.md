# 界面导览

[容量与效率](#capacity) · [作业运维](#applications) · [工作流与调度](#workflows) · [对象存储](#storage) · [模板、告警与治理](#governance)

## SQL 工作台

在元数据树中选择一张表，拖到工作表里，选中一段 SQL 运行。结果区会展示各阶段耗时和已保存的数据。要复查上次执行，请打开[查询历史](SQL.md#history)。要查看两次提交间的数据变化，请[对比快照](SQL.md#snapshots)。

![SQL 工作台按地区统计销售数据](../images/sql-workspace-1440.png)

<a id="capacity"></a>
## 容量与效率

在运行总览切换至 **容量与效率**，选择日期范围和命名空间。先检查固定池和弹性池的最高压力，再按负责人、镜像或工作流缩小作业范围。池和个人 SQL 统计只随时间范围变化。

![容量与效率](../images/capacity-1440.png)

- 池压力取每分钟 CPU 与内存中较大的已分配比例，含系统预留和不可调度容量。75% 起提示关注，90% 起提示高风险。虚拟节点预算未知时不推测余量。
- Spark 曲线仅统计运行期采样。每个时间段先按分钟汇总，再计算均值和观测峰值。缺少指标的分钟不参与使用量计算。短于采样间隔的任务可能没有记录。
- 角色表和 CSV 包含 CPU 申请核分钟最高的 200 个作业实例角色。完整采样时，利用率为使用量均值除以申请量均值，闲置率为 1 减利用率，最低为零。CSV 同时包含两项资源的趋势和分池数据。
- 展开一行查看 UID、镜像与规格依据。至少 15 个样本且指标完整时，单 Pod 峰值 CPU 加 25% 后向上取整至半核，内存加 30% 后向上取整至整 GiB。固定实例数建议按两个资源各自的总峰值加相同余量，除以现有单 Pod 规格，取较大值并向上取整。动态实例数不作固定数量建议。这些估算只用于评审，请结合数据倾斜、GC、内存开销和运行时限压测，分别验证两种调整。
- SQL 按成功请求的耗时分为小于 10 秒、10 至不足 60 秒、至少 60 秒三档。排队时间从提交到网关开始处理。引擎图仅展示匹配到当前用户引擎的时间段，资源申请与提交量按时间关联，不能作为单条语句的实际消耗。

<a id="applications"></a>
## 作业运维

在总览选择命名空间和时间范围。点击等待或失败卡片可查看合并状态，历史卡片还会带上起止时间和归档实例。在作业列表重置筛选可回到全部授权命名空间。批量终止或删除前请确认目标，执行后逐项查看结果。同名重建的作业需要重新选择。

从运行总览查看实时资源及历史提交、失败统计，再在作业列表按命名空间、操作人和状态筛选。

![运行总览](../images/overview-1440.png)

![Spark 作业列表](../images/applications-1440.png)

作业详情展示 Driver/Executor 的资源信息和可选时间范围的历史曲线。持久化 Executor 日志可按时间筛选，并选择正序或倒序。

Driver 日志支持最新/指定行范围、前后翻段及 Loki 时间筛选。

![资源详情](../images/detail-1440.png)

<details>
<summary>查看 Driver 和 Executor 日志</summary>

![Executor 日志](../images/executor-logs-1440.png)

![Driver 日志范围](../images/driver-log-range-1440.png)

</details>

具备提交权限时，可以粘贴 YAML，在服务端预检后核对规范化清单，再确认创建作业。

![YAML 提交](../images/submit-1440.png)

<a id="workflows"></a>
## 工作流与调度

项目组织工作流和任务，拖动节点连接点建立依赖。参数默认值通过表单配置，支持以逻辑调度时间为基准的日期表达式。

[配置 Spark SQL 节点和运行参数](WORKFLOWS.md#sql-tasks)

![工作流任务编辑器](../images/workflow-sql-1440.png)

通过下拉菜单或自定义表达式配置秒级 Cron，预览有效范围内的执行时间，在项目执行历史中查看工作流和任务实例。

<details>
<summary>查看定时配置和执行历史</summary>

![Cron 定时配置](../images/workflow-schedule-1440.png)

![执行历史](../images/workflow-history-1440.png)

</details>

补数预览显示前 50 次，可选择正倒序和失败策略，确认整个范围后持久化并串行执行。

<details>
<summary>查看补数设置</summary>

![补数配置](../images/workflow-backfill-1440.png)

</details>

<a id="storage"></a>
## 对象存储

新建文件夹先保留为临时目录，仅在目录下写入实际文件后形成持久化前缀。搜索覆盖当前目录的文件和子目录名，不进入下级目录。配置与权限说明见[对象存储文档](OBJECT-STORAGE.md)。

![存储桶中的文件和目录](../images/object-storage-1440.png)

如果要查找文件里的值，请打开 Parquet、Avro 或 ORC 文件，使用[搜索整个文件](OBJECT-STORAGE.md#search)。

<a id="governance"></a>
## 模板、告警与治理

复用参数化 YAML 模板并管理版本；诊断规则可匹配已捕获或自定义的故障代码，告警证据关联作业诊断。

![作业模板](../images/templates-1440.png)

<details>
<summary>查看模板参数</summary>

![模板参数编辑器](../images/template-editor-1440.png)

</details>

![告警中心](../images/alerts-1440.png)

<details>
<summary>查看诊断规则</summary>

![诊断规则](../images/diagnostic-rule-1440.png)

</details>

按操作人、操作类型、结果与关键词筛选审计记录。

![操作审计](../images/audit-1440.png)

在用户管理中维护账号、命名空间权限与租户绑定。

<details>
<summary>查看用户管理</summary>

![用户管理](../images/users-1440.png)

</details>

返回[中文 README](../../README.zh-CN.md)。
