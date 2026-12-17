# Spark Control Center

简体中文 · [English](README.md)

Spark Control Center 是面向 Kubernetes 上 Apache Spark 作业的运维控制台，将作业生命周期管理、实时及历史资源指标、Driver UI、Executor 持久化日志、操作审计和权限控制整合为一套可独立部署的应用。

1.8.0 新增 [SQL 独立工作表会话、执行诊断和脚本版本](docs/zh-CN/SQL.md)、[工作流 SQL 节点](docs/zh-CN/WORKFLOWS.md)及 [Parquet、Avro、ORC 数据预览](docs/zh-CN/OBJECT-STORAGE.md)。

## 从任务开始

| 我要做什么 | 从哪里开始 |
| --- | --- |
| 判断集群还能承载多少作业 | 在[运行总览](docs/zh-CN/UI.md)对照固定池和弹性池的申请量、系统预留及剩余容量。点击状态卡片查看同一命名空间和时间范围内的作业。 |
| 处理失败和卡住的作业 | 在作业详情查看事件、Driver 与 Executor 日志、资源曲线和 Spark UI。使用[模板与告警](docs/zh-CN/TEMPLATES-AND-ALERTS.md)复用配置或订阅故障。 |
| 安排周期运行和补数 | 在[项目与工作流](docs/zh-CN/WORKFLOWS.md)编排任务依赖、设置带时区的 Cron，再从执行历史追踪具体作业实例。 |
| 浏览文件或查询 Iceberg | 启用[对象存储](docs/zh-CN/OBJECT-STORAGE.md)管理 S3、MinIO 或 GCS 文件，或使用 [SQL 工作台](docs/zh-CN/SQL.md)通过专用 Kyuubi 查询 Polaris 表。 |
| 委派权限并追踪操作 | 按租户配置模块和命名空间权限，按目录或表细分授权。在操作审计和存储审计中筛选记录并导出当前页。 |

## 功能界面

### 作业运维

| 运行总览 | 作业详情与资源历史 |
| --- | --- |
| ![运行总览](docs/images/overview-1440.png) | ![作业资源历史](docs/images/detail-1440.png) |

### 工作流与自动化

| 工作流与任务 | 定时调度 |
| --- | --- |
| ![工作流编辑器](docs/images/workflow-editor-1440.png) | ![定时任务配置](docs/images/workflow-schedule-1440.png) |

### 配置与治理

| 作业模板 | 操作审计 |
| --- | --- |
| ![作业模板](docs/images/templates-1440.png) | ![操作审计](docs/images/audit-1440.png) |

更多作业、日志、提交、告警和执行历史界面见[界面导览](docs/zh-CN/UI.md)。

### SQL 工作台

![Polaris 表结构与 SQL 查询结果](docs/images/sql-workspace-1440.png)

## 使用文档

- [部署与配置](docs/zh-CN/DEPLOYMENT.md)：容器、Helm、认证、RBAC 与观测服务。
- [模板与告警](docs/zh-CN/TEMPLATES-AND-ALERTS.md)：YAML 参数、版本管理和诊断规则。
- [工作流与调度](docs/zh-CN/WORKFLOWS.md)：租户、任务依赖、Cron、补数和持久化。
- [安全策略](docs/zh-CN/SECURITY.md)：漏洞报告与部署责任。
- [对象存储](docs/zh-CN/OBJECT-STORAGE.md)：可选 S3/MinIO、GCS WIF 插件、目录权限与本地验证。
- [SQL 工作台](docs/zh-CN/SQL.md)：Kyuubi、Polaris、MinIO、表授权与查询参数。
- [API 与环境变量参考](docs/zh-CN/REFERENCE.md)：与源码自动核对的路由、变量和数据库清单。
- [安全加固说明](docs/zh-CN/HARDENING.md)：1.5.3 变更、升级要求与部署边界。

## 技术架构

- **前端：** React、TypeScript、Vite、Ant Design、ECharts
- **后端：** Go HTTP 服务与基于 PostgreSQL 的工作流调度器
- **对象存储：** 可选无状态 Go 服务（8082），主后端通过 HMAC 签名网关访问，S3/MinIO 或 GCS WIF 凭证留在服务端
- **集成：** Kubernetes Spark Operator API、Prometheus、Loki、PostgreSQL、可选 OIDC
- **部署：** 非 root 容器、Nginx 同源 API 代理、Helm、最小范围 RBAC

浏览器只访问同源 `/api`，Kubernetes、Prometheus、Loki、PostgreSQL 和 OIDC 凭证全部保留在服务端。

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

## 许可证

本项目使用 [Apache License 2.0](LICENSE)。
