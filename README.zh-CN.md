# Spark Control Center

[English](README.md) · 简体中文　|　[下载 1.8.0](https://github.com/ApolloMeridian/spark-control-center/releases/tag/v1.8.0) · [部署与升级](docs/zh-CN/DEPLOYMENT.md) · [界面导览](docs/zh-CN/UI.md)

在 Kubernetes 上管理 SparkApplication、查询 Iceberg 表、编排定时任务。Spark Control Center 把作业资源、执行日志、SQL 历史和权限审计放在同一个控制台里。

## SQL 工作台

展开 Polaris 命名空间，把表拖到编辑器中。选中 SQL 按 `Ctrl+Enter` 执行选区，未选中时执行整份工作表。每张工作表有独立的 Kyuubi 会话。

![SQL 工作台中的两张工作表、订单表字段、执行耗时和按地区汇总的结果](docs/images/sql-workspace-1440.png)

上图按地区汇总订单。在结果表中排序、筛选或复制行时，工作台直接读取已保存的结果。执行耗时能帮助判断时间花在排队、会话启动、Kyuubi 执行还是结果写入。

[跟着示例运行查询](docs/zh-CN/SQL.md) · [对比 Iceberg 快照](docs/zh-CN/SQL.md#snapshots) · [管理脚本版本](docs/zh-CN/SQL.md#scripts) · [配置表授权](docs/zh-CN/SQL.md#grants)

## 从文件到定时作业

| 任务 | 操作入口 |
| --- | --- |
| 检查数据文件 | [对象存储](docs/zh-CN/OBJECT-STORAGE.md#search)支持 S3、MinIO 和 GCS。预览 Parquet、Avro、ORC，按多个键搜索整个文件。 |
| 调度 SQL 和 Spark 作业 | 在[项目与工作流](docs/zh-CN/WORKFLOWS.md#sql-tasks)中连接两类节点，配置 Cron、依赖、失败策略和补数。 |
| 排查任务失败 | 从[作业详情](docs/zh-CN/UI.md#applications)查看资源历史、事件、Driver 和 Executor 日志，再进入 Spark UI。 |
| 判断集群还能容纳多少作业 | 在[容量与效率](docs/zh-CN/UI.md#capacity)中对比固定池和弹性池，检查申请量、实测峰值和剩余容量。 |
| 复用配置、追踪异常 | 管理[作业模板和告警规则](docs/zh-CN/TEMPLATES-AND-ALERTS.md)，按诊断指纹订阅故障。 |
| 分配权限、追溯操作 | 从[租户权限](docs/zh-CN/WORKFLOWS.md#access)开始，再按表、视图或存储前缀授权。查看[操作审计](docs/zh-CN/UI.md#governance)。 |

![工作流画布中，数据载入后并行执行 SQL 聚合与质量检查，再发布报表](docs/images/workflow-sql-1440.png)

## 部署选择

| 组件 | 部署条件 |
| --- | --- |
| 控制台与后端 | 基础部署使用前端和后端镜像、PostgreSQL 14+ 及 Spark Operator。Prometheus 提供资源指标，Loki 提供持久化日志。支持本地账号和可选 OIDC。 |
| 对象存储 | 启用 `objectStorage.enabled`。1.8.0 的主服务和预览解码器共用一个镜像，在同一 Pod 中运行。升级时需要同步更新 Chart 和镜像。 |
| SQL 工作台 | 先启用对象存储，再开启 `sql.enabled`。使用独立的 Kyuubi、Polaris 和配套的 SQL Guard JAR。结果保存在授权存储桶的指定前缀。 |

[1.8.0 发布包](https://github.com/ApolloMeridian/spark-control-center/releases/tag/v1.8.0)包含四个镜像 TAR、控制台与专用 Kyuubi 的 Helm Chart，以及独立的 SQL Guard JAR。基础部署只需前端和后端镜像。

```bash
docker load -i spark-control-center-1.8.0.tar
docker load -i spark-control-center-backend-1.8.0.tar
docker load -i spark-control-center-object-storage-1.8.0.tar
docker load -i spark-control-center-sql-1.8.0.tar
```

## Helm 部署

Chart 默认使用真实 API 与 PostgreSQL 登录。对象存储、SQL 工作台和 OIDC 按需启用。端点和已有 Secret 引用集中在一个 values 文件，Mock 模式使用专用示例。

首次安装时运行以下命令生成配置。已有部署请保留原文件，更新镜像标签并核对 [1.8.0 升级说明](docs/zh-CN/DEPLOYMENT.md)。

```bash
helm show values ./spark-control-center-1.8.0.tgz > values-production.local.yaml
```

填写环境配置后部署。

```bash
helm upgrade --install spark-console ./spark-control-center-1.8.0.tgz \
  --namespace spark-console \
  --create-namespace \
  -f values-production.local.yaml
```

请在私有 values 文件中配置镜像仓库、监控命名空间、PostgreSQL Secret 引用、Prometheus/Loki 地址、Ingress 和可选 OIDC。不要向代码库提交密码、Client Secret、访问令牌、证书、kubeconfig 或生产环境专属 values。

完整接口、安全模型、RBAC 行为、Keycloak 配置和高分辨率 Prometheus 配置见[部署与配置说明](docs/zh-CN/DEPLOYMENT.md)。

## 权限模型

- 新 `viewer` 账户默认进入最小权限 `viewer` 租户，仅开放总览、作业、日志和 Spark UI。
- 新 `admin` 账户默认进入全权限 `admin` 租户，并可管理用户、租户和审计。
- 管理员按租户配置模块只读/管理、命名空间与作业操作权限；普通账户可获得明确授予的操作权限。对象存储还需目录级授权。
- 升级保留现有用户与项目的租户归属；历史租户未明确配置前保留原权限。[权限说明](docs/zh-CN/WORKFLOWS.md)。

所有高权限操作都会由后端独立校验，前端隐藏按钮不作为授权依据。

管理员不能绕过数据租户边界。对象存储授权属于目标用户的实际租户，管理员仅可委派自己拥有的连接/桶/前缀/操作范围。非工作流提交的作业继续按授权 Kubernetes 命名空间共享；Kubernetes 资源隔离应使用不同命名空间。

## 安全说明

- 仓库和容器镜像不包含任何生产凭证。
- 密码使用 bcrypt 哈希；随机会话令牌仅以 SHA-256 哈希形式保存。
- 会话使用 HttpOnly/SameSite Cookie，状态变更接口执行同源校验。
- OIDC 使用 Authorization Code Flow + PKCE，并校验 issuer、签名、audience、过期时间、state 和 nonce。
- Spark 作业操作受命名空间限制。资源池统计会列出集群节点，默认还会列出所有 Pod 和节点指标。设置 `overview.resourcePools.includeAllPods: false` 可关闭后两项读取。

## 本地开发

需要 Node.js 22+ 和 npm：

```bash
npm ci
npm run dev
```

本机 `npm run dev` 使用浏览器本地 Mock 数据和 Mock 登录；Helm 默认配置使用真实 API 与 PostgreSQL 登录。

运行前端验证：

```bash
npm test
npm run build
```

后端验证需要 Go 1.26.12 或更新版本：

```bash
cd backend
go test ./...
go vet ./...
cd ../object-storage
go test ./...
go vet ./...
cd ..
npm run docs:check
```

## 容器镜像

使用不含仓库前缀的名称构建：

```bash
export DOCKER_BUILDKIT=1
docker build -t spark-control-center:1.8.0 .
docker build -f backend/Dockerfile -t spark-control-center-backend:1.8.0 .
docker build -f object-storage/Dockerfile -t spark-control-center-object-storage:1.8.0 .
docker build -f sql-gateway/Dockerfile -t spark-control-center-sql:1.8.0 .
```

## 参考资料

[API、环境变量与数据表](docs/zh-CN/REFERENCE.md) · [安全策略](docs/zh-CN/SECURITY.md) · [部署安全加固](docs/zh-CN/HARDENING.md)

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。
