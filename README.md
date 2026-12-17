# Spark Control Center

[简体中文](README.zh-CN.md) · English

Spark Control Center is a web console for operating Apache Spark applications on Kubernetes. It combines application lifecycle operations, live and historical resource metrics, Driver UI access, persisted Executor logs, audit records, and role-based access in one deployable package.

Version 1.8.0 adds [independent SQL worksheets, execution diagnostics and script versions](docs/en/SQL.md), [SQL workflow nodes](docs/en/WORKFLOWS.md) and [Parquet, Avro and ORC previews](docs/en/OBJECT-STORAGE.md).

## Start with a task

| Goal | Where to start |
| --- | --- |
| Check available capacity | Compare Spark requests, other workloads, system reservations and remaining capacity in fixed and elastic pools. Open an [overview card](docs/en/UI.md) to inspect the matching applications. |
| Investigate a failed or stalled job | Open events, Driver and Executor logs, resource history and Spark UI. Reuse a manifest or subscribe to failures with [templates and alerts](docs/en/TEMPLATES-AND-ALERTS.md). |
| Schedule jobs or backfill data | Define dependencies and a time zone for Cron in [projects and workflows](docs/en/WORKFLOWS.md). Follow individual application instances from run history. |
| Browse files or query Iceberg | Enable [object storage](docs/en/OBJECT-STORAGE.md) for S3, MinIO or GCS. Use the [SQL workspace](docs/en/SQL.md) with a dedicated Kyuubi instance to query Polaris tables. |
| Delegate and review access | Configure tenant modules and namespaces, then grant access to prefixes or tables. Filter core and storage audit records and export the current page. |

## Product views

### Application operations

| Overview | Resources and history |
| --- | --- |
| ![Operations overview](docs/images/overview-1440.png) | ![Application resource history](docs/images/detail-1440.png) |

### Workflows and automation

| Workflow and task editor | Scheduling |
| --- | --- |
| ![Workflow editor](docs/images/workflow-editor-1440.png) | ![Schedule configuration](docs/images/workflow-schedule-1440.png) |

### Configuration and governance

| Application templates | Operation audit |
| --- | --- |
| ![Application templates](docs/images/templates-1440.png) | ![Operation audit](docs/images/audit-1440.png) |

See the [UI tour](docs/en/UI.md) for application, log, submission, alert and execution-history views.

### Object storage

| Authorized directories | Text editing |
| --- | --- |
| ![Object storage](docs/images/object-storage-1440.png) | ![Text editor](docs/images/object-storage-editor-1440.png) |

### SQL workspace

![SQL workspace with a Polaris table and query results](docs/images/sql-workspace-1440.png)

## Documentation

- [Deployment and configuration](docs/en/DEPLOYMENT.md): containers, Helm, authentication, RBAC and observability.
- [Templates and alerts](docs/en/TEMPLATES-AND-ALERTS.md): YAML parameters, version management and diagnostic rules.
- [Workflows and scheduling](docs/en/WORKFLOWS.md): tenants, dependencies, Cron, backfills and persistence.
- [Security policy](docs/en/SECURITY.md): vulnerability reporting and deployment responsibilities.
- [Object storage](docs/en/OBJECT-STORAGE.md): optional S3/MinIO and GCS WIF plugin, prefix permissions and local validation.
- [SQL workspace](docs/en/SQL.md) covers Kyuubi, Polaris, grants and results.
- [API/environment reference](docs/en/REFERENCE.md): source-checked route, variable and database inventories.
- [Security hardening](docs/en/HARDENING.md): 1.5.3 changes, upgrade requirements and deployment boundaries.

## Architecture

- **Frontend:** React, TypeScript, Vite, Ant Design, ECharts
- **Backend:** Go HTTP service with a PostgreSQL-backed workflow scheduler
- **Object storage:** optional stateless Go service on port 8082, reached through the backend's HMAC-signed gateway; S3/MinIO or GCS WIF credentials remain server-side
- **SQL workspace:** optional Go gateway with a Spark Catalyst parser, authenticated Kyuubi REST, Polaris Iceberg REST, PostgreSQL grants and private result pages
- **Integrations:** Kubernetes Spark Operator API, Prometheus, Loki, PostgreSQL, optional OIDC
- **Deployment:** non-root container images, Nginx same-origin API proxy, Helm and scoped RBAC

The browser talks only to the same-origin `/api` endpoint. Kubernetes, Prometheus, Loki, PostgreSQL, and OIDC credentials remain server-side.

## Local development

Requirements: Node.js 22+ and npm.

```bash
npm ci
npm run dev
```

Local `npm run dev` uses browser-local mock data and mock authentication. Helm defaults use the real API and PostgreSQL login.

Run validation:

```bash
npm test
npm run build
```

Backend validation requires Go 1.26.12 or later:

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

## Container images

Build images without a registry prefix:

```bash
export DOCKER_BUILDKIT=1
docker build -t spark-control-center:1.8.0 .
docker build -f backend/Dockerfile -t spark-control-center-backend:1.8.0 .
docker build -f object-storage/Dockerfile -t spark-control-center-object-storage:1.8.0 .
docker build -f sql-gateway/Dockerfile -t spark-control-center-sql:1.8.0 .
```

[Release 1.8.0](https://github.com/ApolloMeridian/spark-control-center/releases/tag/v1.8.0) includes four image archives, Helm charts for the console and dedicated Kyuubi, and the standalone SQL Guard JAR. The core deployment needs only the frontend and backend images.

```bash
docker load -i spark-control-center-1.8.0.tar
docker load -i spark-control-center-backend-1.8.0.tar
docker load -i spark-control-center-object-storage-1.8.0.tar
docker load -i spark-control-center-sql-1.8.0.tar
```

## Helm deployment

Chart defaults use the real API and PostgreSQL login. Configure endpoints and existing Secrets in one file. Object storage, SQL and OIDC are opt-in. Use the dedicated example for mock mode.

Generate the file below only for a new installation. On upgrade, keep your existing file, update the image tags and review the [1.8.0 upgrade notes](docs/en/DEPLOYMENT.md).

```bash
helm show values ./spark-control-center-1.8.0.tgz > values-production.local.yaml
```

Configure the environment before deploying.

```bash
helm upgrade --install spark-console ./spark-control-center-1.8.0.tgz \
  --namespace spark-console \
  --create-namespace \
  -f values-production.local.yaml
```

Keep environment-specific deployment settings in an untracked values file. These settings include image locations, watched namespaces, database credential references, observability endpoints, Ingress, and identity-provider metadata.

Never commit actual credentials, access tokens, certificates, kubeconfigs, or production values.

See [Deployment and configuration](docs/en/DEPLOYMENT.md) for the complete interface, security model, RBAC behavior, Keycloak setup, and high-resolution Prometheus configuration.

## Permissions

- New `viewer` accounts enter the minimal `viewer` tenant: overview, applications, logs and Spark UI only.
- New `admin` accounts enter the full-access `admin` tenant and can manage users, tenants and audit records.
- Administrators configure module read/manage access, namespace access and Spark actions per tenant; viewer accounts can receive explicit operational permissions. Object storage additionally requires bucket/prefix/action grants.
- Existing user/project tenant assignments are preserved on upgrade. Legacy tenants retain previous access until explicitly configured. [Permission details](docs/en/WORKFLOWS.md).
- Administrators are not exempt from data tenant boundaries. Storage grants are bound to the recipient's actual tenant and administrators can delegate only their own connection/bucket/prefix/actions. Jobs submitted outside workflows remain shared within the authorized Kubernetes namespace; namespaces are the Kubernetes isolation boundary.

The backend independently checks every privileged operation; hiding a UI button is not treated as authorization.

## Security

- No production credentials are included in this repository or container images.
- Passwords are bcrypt-hashed; random session tokens are stored only as SHA-256 hashes.
- Sessions use HttpOnly/SameSite cookies and state-changing API calls enforce same-origin checks.
- OIDC uses Authorization Code Flow with PKCE and validates issuer, signature, audience, expiry, state, and nonce.
- Spark operations are namespace-scoped. Pool accounting also lists cluster nodes and, by default, Pods and node metrics. Set `overview.resourcePools.includeAllPods: false` to disable the additional Pod and metrics access.

## License

Licensed under the [Apache License 2.0](LICENSE).
