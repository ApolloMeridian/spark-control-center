# Security policy

## Reporting vulnerabilities

Use the repository's GitHub private vulnerability reporting feature. Do not open public issues containing exploit details, credentials, tokens, cluster addresses or other sensitive information. Include the affected version, deployment mode, reproduction steps, impact and suggested mitigation. Maintainers coordinate remediation and disclosure through the private report.

## Deployment responsibilities

See [hardening and upgrade requirements](HARDENING.md) for component isolation and database migration guidance.

- Store database passwords, local administrator passwords and OIDC client secrets in Kubernetes Secrets.
- Terminate TLS before exposing the console.
- Limit Kubernetes RBAC and watched namespaces.
- Protect network access to Prometheus, Loki, PostgreSQL and the identity provider.
- Rotate credentials accidentally disclosed in configuration or logs.
- Review container image provenance and deployment configuration.
- Back up PostgreSQL, which holds identity, audit, permission, workflow, schedule and SQL script data. SQL result pages reside in object storage.

The root [security policy](../../SECURITY.md) is the entry point for GitHub vulnerability reports.

## SQL and storage access

- Restrict the dedicated Kyuubi REST endpoint to the SQL gateway. Keep the engine namespace separate from general Spark job submissions.
- Limit write access to the Guard JAR and staging prefixes to trusted deployment and runtime identities. Review direct storage grants for SQL result pages separately from table grants.
- Treat saved SQL, query history and statements copied into workflow tasks as sensitive. Reference Secrets instead of pasting credentials into a script.
