# Spark Control Center

English · [简体中文](README.zh-CN.md)　|　[Download 1.8.0](https://github.com/ApolloMeridian/spark-control-center/releases/tag/v1.8.0) · [Deployment and upgrades](docs/en/DEPLOYMENT.md) · [UI tour](docs/en/UI.md)

Manage SparkApplications on Kubernetes, query Iceberg tables and schedule pipelines. Spark Control Center brings resource usage, execution logs, SQL history and access audits into one console.

## SQL workspace

Expand a Polaris namespace and drag a table into the editor. Select SQL and press `Ctrl+Enter` to run it, or clear the selection to run the entire worksheet. Each worksheet has its own Kyuubi session.

![Two SQL worksheets, the orders schema, execution timings and regional sales totals](docs/images/sql-workspace-1440.png)

The example groups orders by region. Sort, filter or copy rows from the stored results without rerunning Spark. Use the timing breakdown to see how long the query spent in the queue, starting a session, executing in Kyuubi and saving results.

[Run the example](docs/en/SQL.md) · [Compare Iceberg snapshots](docs/en/SQL.md#snapshots) · [Manage script versions](docs/en/SQL.md#scripts) · [Grant table access](docs/en/SQL.md#grants)

## From file inspection to scheduled jobs

| Task | Where to start |
| --- | --- |
| Check a data file | [Object storage](docs/en/OBJECT-STORAGE.md#search) connects to S3, MinIO or GCS. Preview Parquet, Avro and ORC, then search the entire file for multiple keys. |
| Schedule SQL and Spark jobs | Connect both task types in [Projects and workflows](docs/en/WORKFLOWS.md#sql-tasks). Configure Cron, dependencies, failure handling and backfills. |
| Investigate a failed run | Open [application details](docs/en/UI.md#applications) for resource history, events, Driver and Executor logs, and Spark UI. |
| Estimate remaining cluster capacity | Compare fixed and elastic pools in [Capacity and efficiency](docs/en/UI.md#capacity). Check requests, observed peaks and headroom. |
| Reuse configuration and track failures | Manage [templates and alerts](docs/en/TEMPLATES-AND-ALERTS.md) and subscribe to diagnostic fingerprints. |
| Delegate access and review actions | Start with [tenant permissions](docs/en/WORKFLOWS.md#access), then grant tables, views or storage prefixes. Review the [operation audit](docs/en/UI.md#governance). |

![A workflow loads orders, runs sales SQL and quality checks in parallel, then publishes a report](docs/images/workflow-sql-1440.png)

## Choose your deployment

| Component | Requirements |
| --- | --- |
| Console and backend | Start with frontend and backend images, PostgreSQL 14+ and Spark Operator. Prometheus supplies metrics and Loki retains logs. Use local accounts or optional OIDC. |
| Object storage | Enable `objectStorage.enabled`. The 1.8.0 API and preview decoder share one image and run in the same Pod. Upgrade the chart and image together. |
| SQL workspace | Enable object storage and `sql.enabled`. Use a dedicated Kyuubi instance, Polaris and the matching SQL Guard JAR. Results go to a configured prefix in an authorized bucket. |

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

## Reference

[API, environment and tables](docs/en/REFERENCE.md) · [Security policy](docs/en/SECURITY.md) · [Deployment hardening](docs/en/HARDENING.md)

## License

Licensed under the [Apache License 2.0](LICENSE).
