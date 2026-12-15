package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/localauth"
)

type AuditStore interface {
	Insert(context.Context, domain.OperationAudit) error
	List(context.Context, int) ([]domain.OperationAudit, error)
	UpsertApplications(context.Context, []domain.SparkApplication) error
	HistorySummary(context.Context, time.Time, time.Time, []string) (domain.HistorySummary, error)
	GetApplicationSnapshot(context.Context, string, string) (domain.SparkApplication, error)
	Ping(context.Context) error
	Close()
}

type TemplateStore interface {
	ListTemplates(context.Context, []string, bool) ([]domain.ApplicationTemplate, error)
	GetTemplate(context.Context, string) (domain.ApplicationTemplate, error)
	SaveTemplate(context.Context, domain.ApplicationTemplate) (domain.ApplicationTemplate, error)
	DeleteTemplate(context.Context, string) error
	SetFavorite(context.Context, string, string, string, bool) error
	ListFavorites(context.Context, string) ([]domain.ApplicationFavorite, error)
}

type AlertStore interface {
	ListAlertRules(context.Context, []string) ([]domain.AlertRule, error)
	SaveAlertRule(context.Context, domain.AlertRule) (domain.AlertRule, error)
	DeleteAlertRule(context.Context, string) error
	UpsertAlert(context.Context, domain.Alert) (domain.Alert, bool, error)
	ResolveInactiveAlerts(context.Context, []string) error
	ListAlerts(context.Context, []string) ([]domain.Alert, error)
	UpdateAlertStatus(context.Context, string, string, string, *time.Time, []string) error
	ListFailureFingerprints(context.Context, []string) ([]domain.FailureFingerprint, error)
}

var ErrSnapshotNotFound = errors.New("application snapshot not found")

type PostgresStore struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, dsn string, maxConnections int32) (*PostgresStore, error) {
	poolConfig, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse database configuration: %w", err)
	}
	poolConfig.MaxConns = maxConnections
	poolConfig.MinConns = 1
	poolConfig.MaxConnLifetime = 30 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	store := &PostgresStore{pool: pool}
	if err := store.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	if err := store.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return store, nil
}

func (s *PostgresStore) migrate(ctx context.Context) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(14001401)`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(14001400)`); err != nil {
		return err
	}
	statements := []string{`
CREATE TABLE IF NOT EXISTS operation_audit (
  id text PRIMARY KEY,
  application_name text NOT NULL,
  namespace text NOT NULL,
  operator_name text NOT NULL,
  operation text NOT NULL,
  reason text NOT NULL DEFAULT '',
  occurred_at timestamptz NOT NULL,
  result text NOT NULL CHECK (result IN ('SUCCESS', 'FAILED')),
	  message text NOT NULL
	)`,
		`ALTER TABLE operation_audit ADD COLUMN IF NOT EXISTS sql_details jsonb`,
		`CREATE INDEX IF NOT EXISTS operation_audit_occurred_at_idx ON operation_audit (occurred_at DESC)`,
		`CREATE INDEX IF NOT EXISTS operation_audit_sql_retention_idx ON operation_audit (occurred_at, id) WHERE starts_with(operation, 'SQL_')`,
		`CREATE INDEX IF NOT EXISTS operation_audit_application_idx ON operation_audit (namespace, application_name, occurred_at DESC)`,
		`CREATE TABLE IF NOT EXISTS spark_application_history (
  application_id text PRIMARY KEY,
  cluster_name text NOT NULL,
  namespace text NOT NULL,
  application_name text NOT NULL,
  owner_name text NOT NULL DEFAULT '',
  state text NOT NULL,
  created_at timestamptz NOT NULL,
  started_at timestamptz,
  finished_at timestamptz,
  first_seen_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now()
)`,
		`CREATE INDEX IF NOT EXISTS spark_application_history_created_at_idx ON spark_application_history (created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS spark_application_history_finished_at_idx ON spark_application_history (finished_at DESC)`,
		`ALTER TABLE spark_application_history ADD COLUMN IF NOT EXISTS snapshot jsonb NOT NULL DEFAULT '{}'::jsonb`,
		`ALTER TABLE spark_application_history ADD COLUMN IF NOT EXISTS diagnosis jsonb NOT NULL DEFAULT '[]'::jsonb`,
		`ALTER TABLE spark_application_history ADD COLUMN IF NOT EXISTS purged_at timestamptz`,
		`CREATE TABLE IF NOT EXISTS local_users (
  id text PRIMARY KEY,
  username text NOT NULL,
  username_normalized text NOT NULL UNIQUE,
  display_name text NOT NULL,
  email text NOT NULL DEFAULT '',
  role text NOT NULL CHECK (role IN ('admin', 'viewer')),
  auth_source text NOT NULL DEFAULT 'local',
  oidc_issuer text,
  oidc_subject text,
  password_hash text,
  disabled boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
)`,
		`ALTER TABLE local_users ADD COLUMN IF NOT EXISTS auth_source text NOT NULL DEFAULT 'local'`,
		`ALTER TABLE local_users ADD COLUMN IF NOT EXISTS oidc_issuer text`,
		`ALTER TABLE local_users ADD COLUMN IF NOT EXISTS oidc_subject text`,
		`ALTER TABLE local_users ALTER COLUMN password_hash DROP NOT NULL`,
		`ALTER TABLE local_users ADD COLUMN IF NOT EXISTS namespaces text[]`,
		`UPDATE local_users SET namespaces='{}'::text[] WHERE namespaces IS NULL`,
		`ALTER TABLE local_users ALTER COLUMN namespaces SET DEFAULT '{}'::text[]`,
		`ALTER TABLE local_users ALTER COLUMN namespaces SET NOT NULL`,
		`CREATE INDEX IF NOT EXISTS local_users_role_idx ON local_users (role, disabled)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS local_users_oidc_identity_idx ON local_users (oidc_issuer, oidc_subject) WHERE oidc_subject IS NOT NULL`,
		`CREATE TABLE IF NOT EXISTS local_user_sessions (
  token_hash text PRIMARY KEY,
  user_id text NOT NULL REFERENCES local_users(id) ON DELETE CASCADE,
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now()
)`,
		`CREATE INDEX IF NOT EXISTS local_user_sessions_user_idx ON local_user_sessions (user_id)`,
		`CREATE INDEX IF NOT EXISTS local_user_sessions_expiry_idx ON local_user_sessions (expires_at)`,
		`CREATE TABLE IF NOT EXISTS oidc_login_states (
  state_hash text PRIMARY KEY,
  nonce text NOT NULL,
  code_verifier text NOT NULL,
  redirect_url text NOT NULL,
  return_url text NOT NULL,
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
)`,
		`CREATE INDEX IF NOT EXISTS oidc_login_states_expiry_idx ON oidc_login_states (expires_at)`,
		`CREATE TABLE IF NOT EXISTS application_settings (
  setting_key text PRIMARY KEY,
  setting_value text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
)`,
		`CREATE TABLE IF NOT EXISTS application_templates (
  id text PRIMARY KEY,
  name text NOT NULL,
  description text NOT NULL DEFAULT '',
  namespace text NOT NULL,
  manifest text NOT NULL,
  parameters jsonb NOT NULL DEFAULT '[]'::jsonb,
  current_version integer NOT NULL DEFAULT 1,
  disabled boolean NOT NULL DEFAULT false,
  created_by text NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  UNIQUE(namespace, name)
)`,
		`CREATE INDEX IF NOT EXISTS application_templates_namespace_idx ON application_templates (namespace, disabled, updated_at DESC)`,
		`CREATE TABLE IF NOT EXISTS application_template_versions (
  template_id text NOT NULL REFERENCES application_templates(id) ON DELETE CASCADE,
  version integer NOT NULL,
  manifest text NOT NULL,
  parameters jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_by text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY(template_id, version)
)`,
		`CREATE TABLE IF NOT EXISTS application_favorites (
  user_id text NOT NULL REFERENCES local_users(id) ON DELETE CASCADE,
  namespace text NOT NULL,
  application_name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(user_id, namespace, application_name)
)`,
		`CREATE TABLE IF NOT EXISTS alert_rules (
  id text PRIMARY KEY,
  name text NOT NULL,
  rule_type text NOT NULL,
  namespaces text[] NOT NULL DEFAULT '{}',
  enabled boolean NOT NULL DEFAULT true,
  threshold_minutes integer NOT NULL DEFAULT 0,
  threshold_value double precision NOT NULL DEFAULT 0,
  minimum_retries integer NOT NULL DEFAULT 0,
  severity text NOT NULL DEFAULT 'warning',
  notify_webhook boolean NOT NULL DEFAULT false,
	current_version integer NOT NULL DEFAULT 1,
  created_by text NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
)`,
		`ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS current_version integer NOT NULL DEFAULT 1`,
		`ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS diagnostic_codes text[] NOT NULL DEFAULT '{}'`,
		`CREATE TABLE IF NOT EXISTS alert_rule_versions (
  rule_id text NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
  version integer NOT NULL,
  snapshot jsonb NOT NULL,
  created_by text NOT NULL,
  created_at timestamptz NOT NULL,
  PRIMARY KEY(rule_id, version)
)`,
		`CREATE TABLE IF NOT EXISTS application_alerts (
  id text PRIMARY KEY,
  rule_id text NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
  rule_name text NOT NULL,
  namespace text NOT NULL,
  application_name text NOT NULL,
  fingerprint text NOT NULL,
  severity text NOT NULL,
  status text NOT NULL,
  summary text NOT NULL,
  evidence jsonb NOT NULL DEFAULT '[]'::jsonb,
  confidence text NOT NULL DEFAULT 'medium',
  recommendation text NOT NULL DEFAULT '',
  first_seen_at timestamptz NOT NULL,
  last_seen_at timestamptz NOT NULL,
  acknowledged_by text NOT NULL DEFAULT '',
  acknowledged_at timestamptz,
  silenced_until timestamptz,
  recovered_at timestamptz,
  UNIQUE(rule_id, namespace, application_name, fingerprint)
)`,
		`CREATE INDEX IF NOT EXISTS application_alerts_status_idx ON application_alerts (status, last_seen_at DESC)`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("migrate audit schema: %w", err)
		}
	}
	if err := s.migrateWorkflows(ctx, tx); err != nil {
		return err
	}
	if err := s.migrateTenantScope(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) Insert(ctx context.Context, audit domain.OperationAudit) error {
	return insertOperationAudit(ctx, s.pool, audit)
}

func insertOperationAudit(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, audit domain.OperationAudit) error {
	when, err := time.Parse(time.RFC3339Nano, audit.Timestamp)
	if err != nil {
		return fmt.Errorf("parse audit timestamp: %w", err)
	}
	_, err = db.Exec(ctx, `
INSERT INTO operation_audit
  (id, application_name, namespace, operator_name, operation, reason, occurred_at, result, message,tenant_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		audit.ID, audit.ApplicationName, audit.Namespace, audit.Operator, audit.Operation,
		audit.Reason, when, audit.Result, audit.Message, audit.TenantID)
	if err != nil {
		return fmt.Errorf("insert audit record: %w", err)
	}
	return nil
}

func (s *PostgresStore) List(ctx context.Context, limit int) ([]domain.OperationAudit, error) {
	if limit <= 0 || limit > 5000 {
		limit = 1000
	}
	rows, err := s.pool.Query(ctx, `
SELECT id, application_name, namespace, operator_name, operation, reason, occurred_at, result, message,tenant_id,sql_details
FROM operation_audit ORDER BY occurred_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("query audit records: %w", err)
	}
	defer rows.Close()
	result := make([]domain.OperationAudit, 0)
	for rows.Next() {
		var audit domain.OperationAudit
		var when time.Time
		if err := rows.Scan(&audit.ID, &audit.ApplicationName, &audit.Namespace, &audit.Operator,
			&audit.Operation, &audit.Reason, &when, &audit.Result, &audit.Message, &audit.TenantID, &audit.SQLDetails); err != nil {
			return nil, fmt.Errorf("scan audit record: %w", err)
		}
		audit.Timestamp = when.UTC().Format(time.RFC3339Nano)
		result = append(result, audit)
	}
	return result, rows.Err()
}

func (s *PostgresStore) UpsertApplications(ctx context.Context, applications []domain.SparkApplication) error {
	if len(applications) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin application history transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, app := range applications {
		createdAt, err := time.Parse(time.RFC3339, app.CreatedAt)
		if err != nil {
			return fmt.Errorf("parse created time for %s/%s: %w", app.Namespace, app.Name, err)
		}
		snapshot, err := json.Marshal(app)
		if err != nil {
			return fmt.Errorf("encode application snapshot for %s/%s: %w", app.Namespace, app.Name, err)
		}
		diagnostics := app.Diagnostics
		if diagnostics == nil {
			diagnostics = []domain.ApplicationDiagnostic{}
		}
		diagnosis, err := json.Marshal(diagnostics)
		if err != nil {
			return fmt.Errorf("encode application diagnosis for %s/%s: %w", app.Namespace, app.Name, err)
		}
		_, err = tx.Exec(ctx, `
INSERT INTO spark_application_history
  (application_id, cluster_name, namespace, application_name, owner_name, state, created_at, started_at, finished_at, snapshot, diagnosis, tenant_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,CASE WHEN $12='' THEN '' ELSE COALESCE((SELECT p.tenant_id FROM workflow_task_runs t JOIN projects p ON p.id=t.project_id WHERE t.id=$12),(SELECT r.tenant_id FROM workflow_resources r WHERE r.task_id=$12 AND r.namespace=$3 AND r.application_name=$4)) END)
ON CONFLICT (application_id) DO UPDATE SET
  tenant_id=COALESCE(spark_application_history.tenant_id,EXCLUDED.tenant_id),
  cluster_name=EXCLUDED.cluster_name,
  namespace=EXCLUDED.namespace,
  application_name=EXCLUDED.application_name,
  owner_name=EXCLUDED.owner_name,
  state=EXCLUDED.state,
  created_at=EXCLUDED.created_at,
  started_at=COALESCE(EXCLUDED.started_at, spark_application_history.started_at),
  finished_at=COALESCE(EXCLUDED.finished_at, spark_application_history.finished_at),
  snapshot=CASE
    WHEN COALESCE(EXCLUDED.snapshot->>'yaml', '') <> '' THEN EXCLUDED.snapshot || jsonb_build_object(
      'logs',CASE WHEN jsonb_array_length(COALESCE(NULLIF(EXCLUDED.snapshot->'logs','null'::jsonb),'[]'::jsonb))>0 THEN EXCLUDED.snapshot->'logs' ELSE COALESCE(spark_application_history.snapshot->'logs','[]'::jsonb) END,
      'events',CASE WHEN jsonb_array_length(COALESCE(NULLIF(EXCLUDED.snapshot->'events','null'::jsonb),'[]'::jsonb))>0 THEN EXCLUDED.snapshot->'events' ELSE COALESCE(spark_application_history.snapshot->'events','[]'::jsonb) END,
      'metrics',CASE WHEN jsonb_array_length(COALESCE(NULLIF(EXCLUDED.snapshot->'metrics','null'::jsonb),'[]'::jsonb))>0 THEN EXCLUDED.snapshot->'metrics' ELSE COALESCE(spark_application_history.snapshot->'metrics','[]'::jsonb) END)
    WHEN spark_application_history.snapshot = '{}'::jsonb THEN EXCLUDED.snapshot
    ELSE spark_application_history.snapshot || (EXCLUDED.snapshot - 'yaml' - 'logs' - 'events' - 'metrics')
  END,
  diagnosis=CASE
    WHEN jsonb_array_length(EXCLUDED.diagnosis) > 0 THEN EXCLUDED.diagnosis
    ELSE spark_application_history.diagnosis
  END,
  last_seen_at=now()
WHERE spark_application_history.purged_at IS NULL`,
			app.ID, app.Cluster, app.Namespace, app.Name, app.Owner, app.State, createdAt,
			optionalTime(app.StartedAt), optionalTime(app.FinishedAt), snapshot, diagnosis, app.WorkflowTaskID)
		if err != nil {
			return fmt.Errorf("upsert application history for %s/%s: %w", app.Namespace, app.Name, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit application history transaction: %w", err)
	}
	return nil
}

func (s *PostgresStore) HistorySummary(ctx context.Context, from, to time.Time, namespaces []string) (domain.HistorySummary, error) {
	result := domain.HistorySummary{From: from.UTC().Format(time.RFC3339Nano), To: to.UTC().Format(time.RFC3339Nano)}
	err := s.pool.QueryRow(ctx, `
SELECT
  count(*) FILTER (WHERE created_at >= $1 AND created_at <= $2 AND (COALESCE(cardinality($3::text[]),0)=0 OR namespace=ANY($3))),
  count(*) FILTER (
    WHERE state IN ('FAILED', 'SUBMISSION_FAILED')
      AND COALESCE(finished_at, last_seen_at) >= $1
      AND COALESCE(finished_at, last_seen_at) <= $2
      AND (COALESCE(cardinality($3::text[]),0)=0 OR namespace=ANY($3))
  )
FROM spark_application_history h WHERE h.purged_at IS NULL AND h.snapshot<>'{}'::jsonb AND ($4='' OR h.tenant_id='' OR h.tenant_id=$4)
AND NOT EXISTS(SELECT 1 FROM workflow_resources w JOIN live_applications l ON l.namespace=w.namespace AND l.application_name=w.application_name WHERE l.application_id=h.application_id AND $4<>'' AND w.tenant_id<>$4)`, from, to, namespaces, domain.TenantScope(ctx)).Scan(&result.Submitted, &result.Failed)
	if err != nil {
		return domain.HistorySummary{}, fmt.Errorf("query application history summary: %w", err)
	}
	return result, nil
}

func (s *PostgresStore) GetApplicationSnapshot(ctx context.Context, namespace, name string) (domain.SparkApplication, error) {
	var data []byte
	var seen time.Time
	err := s.pool.QueryRow(ctx, `
SELECT snapshot,last_seen_at FROM spark_application_history
WHERE namespace=$1 AND application_name=$2 AND snapshot <> '{}'::jsonb AND ($3='' OR tenant_id='' OR tenant_id=$3)
ORDER BY created_at DESC,application_id LIMIT 1`, namespace, name, domain.TenantScope(ctx)).Scan(&data, &seen)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SparkApplication{}, ErrSnapshotNotFound
	}
	if err != nil {
		return domain.SparkApplication{}, fmt.Errorf("query application snapshot: %w", err)
	}
	var app domain.SparkApplication
	if err := json.Unmarshal(data, &app); err != nil {
		return domain.SparkApplication{}, fmt.Errorf("decode application snapshot: %w", err)
	}
	app.Historical = true
	app.LastObservedAt = seen.UTC().Format(time.RFC3339Nano)
	return app, nil
}

func (s *PostgresStore) BootstrapInitialAdmin(ctx context.Context, user domain.User, normalized, passwordHash string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin initial administrator transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('spark-control-center-local-auth'))`); err != nil {
		return err
	}
	var bootstrapped bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM application_settings WHERE setting_key='local_auth_bootstrapped')`).Scan(&bootstrapped); err != nil {
		return fmt.Errorf("read local authentication bootstrap state: %w", err)
	}
	if bootstrapped {
		return tx.Commit(ctx)
	}
	createdAt, err := time.Parse(time.RFC3339Nano, user.CreatedAt)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
INSERT INTO local_users (id, username, username_normalized, display_name, email, role, namespaces, auth_source, password_hash, disabled, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,COALESCE($7::text[], '{}'::text[]),'local',$8,false,$9,$9)`, user.ID, user.Username, normalized, user.DisplayName, user.Email, user.Role, user.Namespaces, passwordHash, createdAt)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE local_users SET tenant_id='admin' WHERE id=$1`, user.ID)
	}
	if isUniqueViolation(err) {
		return localauth.ErrUsernameExists
	}
	if err != nil {
		return fmt.Errorf("create initial administrator: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO application_settings (setting_key, setting_value) VALUES ('local_auth_bootstrapped', 'true')`); err != nil {
		return fmt.Errorf("save local authentication bootstrap state: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) FindUserCredentials(ctx context.Context, normalized string) (domain.User, string, error) {
	var user domain.User
	var passwordHash string
	var createdAt, updatedAt time.Time
	err := s.pool.QueryRow(ctx, `
SELECT id, username, display_name, email, role, namespaces, tenant_id, auth_source, disabled, created_at, updated_at, password_hash
FROM local_users WHERE username_normalized=$1 AND auth_source='local'`, normalized).Scan(
		&user.ID, &user.Username, &user.DisplayName, &user.Email, &user.Role, &user.Namespaces, &user.TenantID, &user.AuthSource, &user.Disabled, &createdAt, &updatedAt, &passwordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, "", localauth.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, "", fmt.Errorf("query user credentials: %w", err)
	}
	setUserTimes(&user, createdAt, updatedAt)
	return user, passwordHash, nil
}

func (s *PostgresStore) FindUserByID(ctx context.Context, id string) (domain.User, error) {
	var user domain.User
	var createdAt, updatedAt time.Time
	err := s.pool.QueryRow(ctx, `
SELECT id, username, display_name, email, role, namespaces, tenant_id, auth_source, disabled, created_at, updated_at
FROM local_users WHERE id=$1`, id).Scan(&user.ID, &user.Username, &user.DisplayName, &user.Email, &user.Role, &user.Namespaces, &user.TenantID, &user.AuthSource, &user.Disabled, &createdAt, &updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, localauth.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("query user: %w", err)
	}
	setUserTimes(&user, createdAt, updatedAt)
	return s.ApplyTenantPermissions(ctx, user)
}

func (s *PostgresStore) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id, username, display_name, email, role, namespaces, tenant_id, auth_source, disabled, created_at, updated_at
FROM local_users ORDER BY created_at ASC, username ASC`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := make([]domain.User, 0)
	for rows.Next() {
		var user domain.User
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&user.ID, &user.Username, &user.DisplayName, &user.Email, &user.Role, &user.Namespaces, &user.TenantID, &user.AuthSource, &user.Disabled, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan user: %w", err)
		}
		setUserTimes(&user, createdAt, updatedAt)
		users = append(users, user)
	}
	return users, rows.Err()
}

func (s *PostgresStore) CreateUser(ctx context.Context, user domain.User, normalized, passwordHash string) error {
	createdAt, err := time.Parse(time.RFC3339Nano, user.CreatedAt)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
INSERT INTO local_users (id, username, username_normalized, display_name, email, role, namespaces, auth_source, password_hash, disabled, created_at, updated_at, tenant_id)
VALUES ($1,$2,$3,$4,$5,$6,COALESCE($7::text[], '{}'::text[]),'local',$8,$9,$10,$10,COALESCE(NULLIF($11,''),'default'))`, user.ID, user.Username, normalized, user.DisplayName, user.Email, user.Role, user.Namespaces, passwordHash, user.Disabled, createdAt, user.TenantID)
	if isUniqueViolation(err) {
		return localauth.ErrUsernameExists
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return fmt.Errorf("%w: tenant does not exist", localauth.ErrInvalidInput)
	}
	if err != nil {
		return fmt.Errorf("create user: %w", err)
	}
	if user.TenantID == "" {
		user.TenantID = "default"
	}
	if err := insertUserAudit(ctx, tx, nil, &user, false); err != nil {
		return fmt.Errorf("persist user creation audit: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) UpdateUser(ctx context.Context, user domain.User, passwordHash *string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('spark-control-center-local-auth'))`); err != nil {
		return err
	}
	before := domain.User{ID: user.ID}
	if err := tx.QueryRow(ctx, `SELECT username,role,disabled,auth_source,tenant_id,display_name,email,namespaces FROM local_users WHERE id=$1 FOR UPDATE`, user.ID).Scan(&before.Username, &before.Role, &before.Disabled, &before.AuthSource, &before.TenantID, &before.DisplayName, &before.Email, &before.Namespaces); errors.Is(err, pgx.ErrNoRows) {
		return localauth.ErrUserNotFound
	} else if err != nil {
		return err
	}
	if before.AuthSource == "local" && before.Role == domain.RoleAdmin && !before.Disabled && (user.Role != domain.RoleAdmin || user.Disabled) {
		var activeAdmins int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM local_users WHERE role='admin' AND auth_source='local' AND disabled=false`).Scan(&activeAdmins); err != nil {
			return err
		}
		if activeAdmins <= 1 {
			return localauth.ErrLastAdmin
		}
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, user.UpdatedAt)
	if err != nil {
		return err
	}
	command, err := tx.Exec(ctx, `
UPDATE local_users SET display_name=$2, email=$3, role=$4, namespaces=COALESCE($5::text[], '{}'::text[]), disabled=$6, updated_at=$7,
password_hash=COALESCE($8, password_hash), tenant_id=COALESCE(NULLIF($9,''),'default') WHERE id=$1`, user.ID, user.DisplayName, user.Email, user.Role, user.Namespaces, user.Disabled, updatedAt, passwordHash, user.TenantID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return fmt.Errorf("%w: tenant does not exist", localauth.ErrInvalidInput)
	}
	if err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if command.RowsAffected() == 0 {
		return localauth.ErrUserNotFound
	}
	user.Username = before.Username
	if user.TenantID == "" {
		user.TenantID = "default"
	}
	if err := insertUserAudit(ctx, tx, &before, &user, passwordHash != nil); err != nil {
		return fmt.Errorf("persist user update audit: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) DeleteUser(ctx context.Context, id string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('spark-control-center-local-auth'))`); err != nil {
		return err
	}
	before := domain.User{ID: id}
	if err := tx.QueryRow(ctx, `SELECT username,role,disabled,auth_source,tenant_id FROM local_users WHERE id=$1 FOR UPDATE`, id).Scan(&before.Username, &before.Role, &before.Disabled, &before.AuthSource, &before.TenantID); errors.Is(err, pgx.ErrNoRows) {
		return localauth.ErrUserNotFound
	} else if err != nil {
		return err
	}
	if before.AuthSource == "local" && before.Role == domain.RoleAdmin && !before.Disabled {
		var activeAdmins int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM local_users WHERE role='admin' AND auth_source='local' AND disabled=false`).Scan(&activeAdmins); err != nil {
			return err
		}
		if activeAdmins <= 1 {
			return localauth.ErrLastAdmin
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM local_users WHERE id=$1`, id); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if err := insertUserAudit(ctx, tx, &before, nil, false); err != nil {
		return fmt.Errorf("persist user deletion audit: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) CreateSession(ctx context.Context, session domain.UserSession) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM local_user_sessions WHERE expires_at <= now()`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO local_user_sessions (token_hash, user_id, expires_at) VALUES ($1,$2,$3)`, session.TokenHash, session.UserID, session.ExpiresAt); err != nil {
		return fmt.Errorf("create user session: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) FindSession(ctx context.Context, tokenHash string, now time.Time) (domain.User, domain.UserSession, error) {
	var user domain.User
	var session domain.UserSession
	var createdAt, updatedAt time.Time
	err := s.pool.QueryRow(ctx, `
SELECT u.id, u.username, u.display_name, u.email, u.role, u.namespaces, u.tenant_id, u.auth_source, u.disabled, u.created_at, u.updated_at,
       s.token_hash, s.user_id, s.expires_at
FROM local_user_sessions s JOIN local_users u ON u.id=s.user_id
WHERE s.token_hash=$1 AND s.expires_at>$2`, tokenHash, now).Scan(
		&user.ID, &user.Username, &user.DisplayName, &user.Email, &user.Role, &user.Namespaces, &user.TenantID, &user.AuthSource, &user.Disabled, &createdAt, &updatedAt,
		&session.TokenHash, &session.UserID, &session.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.UserSession{}, localauth.ErrUserNotFound
	}
	if err != nil {
		return domain.User{}, domain.UserSession{}, fmt.Errorf("query user session: %w", err)
	}
	setUserTimes(&user, createdAt, updatedAt)
	_, _ = s.pool.Exec(ctx, `UPDATE local_user_sessions SET last_seen_at=now() WHERE token_hash=$1 AND last_seen_at<now()-interval '1 minute'`, tokenHash)
	return user, session, nil
}

func (s *PostgresStore) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM local_user_sessions WHERE token_hash=$1`, tokenHash)
	return err
}

func (s *PostgresStore) DeleteSessionsForUser(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM local_user_sessions WHERE user_id=$1`, userID)
	return err
}

func (s *PostgresStore) UpsertOIDCUser(ctx context.Context, candidate domain.User, normalized, issuer, subject string, autoCreate bool) (domain.User, error) {
	if candidate.Namespaces == nil {
		candidate.Namespaces = []string{}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.User{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('spark-control-center-local-auth'))`); err != nil {
		return domain.User{}, err
	}
	var user domain.User
	var createdAt, updatedAt time.Time
	err = tx.QueryRow(ctx, `
SELECT id, username, display_name, email, role, namespaces, tenant_id, auth_source, disabled, created_at, updated_at
FROM local_users WHERE oidc_issuer=$1 AND oidc_subject=$2 FOR UPDATE`, issuer, subject).Scan(
		&user.ID, &user.Username, &user.DisplayName, &user.Email, &user.Role, &user.Namespaces, &user.TenantID, &user.AuthSource, &user.Disabled, &createdAt, &updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		if !autoCreate {
			return domain.User{}, localauth.ErrUserNotFound
		}
		createdAt, err = time.Parse(time.RFC3339Nano, candidate.CreatedAt)
		if err != nil {
			return domain.User{}, err
		}
		_, err = tx.Exec(ctx, `
INSERT INTO local_users (id, username, username_normalized, display_name, email, role, namespaces, auth_source, oidc_issuer, oidc_subject, password_hash, disabled, created_at, updated_at, tenant_id)
VALUES ($1,$2,$3,$4,$5,$6,COALESCE($7::text[], '{}'::text[]),'oidc',$8,$9,NULL,false,$10,$10,$11)`, candidate.ID, candidate.Username, normalized, candidate.DisplayName, candidate.Email, candidate.Role, candidate.Namespaces, issuer, subject, createdAt, domain.DefaultTenant(candidate.Role))
		if isUniqueViolation(err) {
			return domain.User{}, localauth.ErrUsernameExists
		}
		if err != nil {
			return domain.User{}, fmt.Errorf("create OIDC user: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return domain.User{}, err
		}
		candidate.TenantID = domain.DefaultTenant(candidate.Role)
		return candidate, nil
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("query OIDC user: %w", err)
	}
	setUserTimes(&user, createdAt, updatedAt)
	user.Username = candidate.Username
	user.DisplayName = candidate.DisplayName
	user.Email = candidate.Email
	if user.Role != candidate.Role && user.TenantID == domain.DefaultTenant(user.Role) {
		user.TenantID = domain.DefaultTenant(candidate.Role)
	}
	user.Role = candidate.Role
	user.AuthSource = "oidc"
	user.UpdatedAt = candidate.UpdatedAt
	updatedAt, err = time.Parse(time.RFC3339Nano, candidate.UpdatedAt)
	if err != nil {
		return domain.User{}, err
	}
	_, err = tx.Exec(ctx, `
UPDATE local_users SET username=$2, username_normalized=$3, display_name=$4, email=$5, role=$6,
auth_source='oidc', updated_at=$7, tenant_id=$8 WHERE id=$1`, user.ID, user.Username, normalized, user.DisplayName, user.Email, user.Role, updatedAt, user.TenantID)
	if isUniqueViolation(err) {
		return domain.User{}, localauth.ErrUsernameExists
	}
	if err != nil {
		return domain.User{}, fmt.Errorf("update OIDC user: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.User{}, err
	}
	return user, nil
}

func (s *PostgresStore) SaveOIDCLoginState(ctx context.Context, state domain.OIDCLoginState) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM oidc_login_states WHERE expires_at <= now()`); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
INSERT INTO oidc_login_states (state_hash, nonce, code_verifier, redirect_url, return_url, expires_at)
VALUES ($1,$2,$3,$4,$5,$6)`, state.StateHash, state.Nonce, state.CodeVerifier, state.RedirectURL, state.ReturnURL, state.ExpiresAt)
	if err != nil {
		return fmt.Errorf("save OIDC login state: %w", err)
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) ConsumeOIDCLoginState(ctx context.Context, stateHash string, now time.Time) (domain.OIDCLoginState, error) {
	var state domain.OIDCLoginState
	err := s.pool.QueryRow(ctx, `
DELETE FROM oidc_login_states WHERE state_hash=$1 AND expires_at>$2
RETURNING state_hash, nonce, code_verifier, redirect_url, return_url, expires_at`, stateHash, now).Scan(
		&state.StateHash, &state.Nonce, &state.CodeVerifier, &state.RedirectURL, &state.ReturnURL, &state.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.OIDCLoginState{}, localauth.ErrUnauthorized
	}
	if err != nil {
		return domain.OIDCLoginState{}, fmt.Errorf("consume OIDC login state: %w", err)
	}
	return state, nil
}

func setUserTimes(user *domain.User, createdAt, updatedAt time.Time) {
	user.CreatedAt = createdAt.UTC().Format(time.RFC3339Nano)
	user.UpdatedAt = updatedAt.UTC().Format(time.RFC3339Nano)
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func optionalTime(value string) any {
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil
	}
	return parsed
}

var ErrTemplateNotFound = errors.New("application template not found")
var ErrAlertNotFound = errors.New("application alert not found")

func (s *PostgresStore) ListTemplates(ctx context.Context, namespaces []string, includeDisabled bool) ([]domain.ApplicationTemplate, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id,name,description,namespace,manifest,parameters,current_version,disabled,created_by,created_at,updated_at
FROM application_templates
WHERE (COALESCE(cardinality($1::text[]),0)=0 OR namespace=ANY($1)) AND ($2 OR NOT disabled) AND ($3='' OR tenant_id=$3)
ORDER BY updated_at DESC`, namespaces, includeDisabled, domain.TenantScope(ctx))
	if err != nil {
		return nil, fmt.Errorf("list application templates: %w", err)
	}
	defer rows.Close()
	result := []domain.ApplicationTemplate{}
	for rows.Next() {
		item, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

type rowScanner interface{ Scan(...any) error }

func scanTemplate(row rowScanner) (domain.ApplicationTemplate, error) {
	var item domain.ApplicationTemplate
	var parameters []byte
	var created, updated time.Time
	if err := row.Scan(&item.ID, &item.Name, &item.Description, &item.Namespace, &item.Manifest, &parameters, &item.Version, &item.Disabled, &item.CreatedBy, &created, &updated); err != nil {
		return item, fmt.Errorf("scan application template: %w", err)
	}
	if err := json.Unmarshal(parameters, &item.Parameters); err != nil {
		return item, fmt.Errorf("decode template parameters: %w", err)
	}
	item.CreatedAt, item.UpdatedAt = created.UTC().Format(time.RFC3339Nano), updated.UTC().Format(time.RFC3339Nano)
	return item, nil
}

func (s *PostgresStore) GetTemplate(ctx context.Context, id string) (domain.ApplicationTemplate, error) {
	item, err := scanTemplate(s.pool.QueryRow(ctx, `
SELECT id,name,description,namespace,manifest,parameters,current_version,disabled,created_by,created_at,updated_at
FROM application_templates WHERE id=$1 AND ($2='' OR tenant_id=$2)`, id, domain.TenantScope(ctx)))
	if errors.Is(err, pgx.ErrNoRows) || (err != nil && strings.Contains(err.Error(), "no rows")) {
		return item, ErrTemplateNotFound
	}
	if err != nil {
		return item, err
	}
	rows, err := s.pool.Query(ctx, `SELECT version,manifest,created_by,created_at,parameters FROM application_template_versions WHERE template_id=$1 ORDER BY version DESC`, id)
	if err != nil {
		return item, err
	}
	defer rows.Close()
	for rows.Next() {
		var version domain.TemplateVersion
		var at time.Time
		var parameters []byte
		if err := rows.Scan(&version.Version, &version.Manifest, &version.CreatedBy, &at, &parameters); err != nil {
			return item, err
		}
		if err := json.Unmarshal(parameters, &version.Parameters); err != nil {
			return item, err
		}
		version.CreatedAt = at.UTC().Format(time.RFC3339Nano)
		item.Versions = append(item.Versions, version)
	}
	return item, rows.Err()
}

func (s *PostgresStore) SaveTemplate(ctx context.Context, item domain.ApplicationTemplate) (domain.ApplicationTemplate, error) {
	now := time.Now().UTC()
	params, err := json.Marshal(item.Parameters)
	if err != nil {
		return item, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return item, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if item.ID == "" {
		item.ID = fmt.Sprintf("tpl-%d", now.UnixNano())
		item.Version = 1
		item.CreatedAt = now.Format(time.RFC3339Nano)
		item.UpdatedAt = item.CreatedAt
		_, err = tx.Exec(ctx, `INSERT INTO application_templates (id,name,description,namespace,manifest,parameters,current_version,disabled,created_by,created_at,updated_at,tenant_id) VALUES ($1,$2,$3,$4,$5,$6,1,$7,$8,$9,$9,$10)`, item.ID, item.Name, item.Description, item.Namespace, item.Manifest, params, item.Disabled, item.CreatedBy, now, domain.WriteTenant(ctx))
	} else {
		var created time.Time
		err = tx.QueryRow(ctx, `UPDATE application_templates SET name=$2,description=$3,namespace=$4,manifest=$5,parameters=$6,current_version=max_version+1,max_version=max_version+1,disabled=$7,updated_at=$8 WHERE id=$1 AND ($9='' OR tenant_id=$9) RETURNING current_version,created_at`, item.ID, item.Name, item.Description, item.Namespace, item.Manifest, params, item.Disabled, now, domain.TenantScope(ctx)).Scan(&item.Version, &created)
		item.CreatedAt = created.UTC().Format(time.RFC3339Nano)
		item.UpdatedAt = now.Format(time.RFC3339Nano)
	}
	if err != nil {
		return item, fmt.Errorf("save application template: %w", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO application_template_versions (template_id,version,manifest,parameters,created_by,created_at) VALUES ($1,$2,$3,$4,$5,$6)`, item.ID, item.Version, item.Manifest, params, item.CreatedBy, now)
	if err != nil {
		return item, fmt.Errorf("save template version: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return item, err
	}
	return item, nil
}

func (s *PostgresStore) DeleteTemplate(ctx context.Context, id string) error {
	result, err := s.pool.Exec(ctx, `DELETE FROM application_templates WHERE id=$1 AND ($2='' OR tenant_id=$2)`, id, domain.TenantScope(ctx))
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrTemplateNotFound
	}
	return nil
}

func (s *PostgresStore) SetFavorite(ctx context.Context, userID, namespace, application string, favorite bool) error {
	if favorite {
		_, err := s.pool.Exec(ctx, `INSERT INTO application_favorites (user_id,namespace,application_name) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING`, userID, namespace, application)
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM application_favorites WHERE user_id=$1 AND namespace=$2 AND application_name=$3`, userID, namespace, application)
	return err
}

func (s *PostgresStore) ListFavorites(ctx context.Context, userID string) ([]domain.ApplicationFavorite, error) {
	rows, err := s.pool.Query(ctx, `SELECT namespace,application_name FROM application_favorites WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.ApplicationFavorite{}
	for rows.Next() {
		var x domain.ApplicationFavorite
		x.UserID = userID
		if err := rows.Scan(&x.Namespace, &x.Application); err != nil {
			return nil, err
		}
		result = append(result, x)
	}
	return result, rows.Err()
}

func (s *PostgresStore) ListAlertRules(ctx context.Context, namespaces []string) ([]domain.AlertRule, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,name,rule_type,namespaces,enabled,threshold_minutes,threshold_value,minimum_retries,severity,notify_webhook,current_version,created_by,created_at,updated_at,diagnostic_codes,tenant_id FROM alert_rules WHERE (COALESCE(cardinality($1::text[]),0)=0 OR cardinality(namespaces)=0 OR namespaces && $1) AND ($2='' OR tenant_id=$2) ORDER BY updated_at DESC`, namespaces, domain.TenantScope(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.AlertRule{}
	for rows.Next() {
		var x domain.AlertRule
		var c, u time.Time
		if err := rows.Scan(&x.ID, &x.Name, &x.Type, &x.Namespaces, &x.Enabled, &x.ThresholdMinutes, &x.ThresholdValue, &x.MinimumRetries, &x.Severity, &x.NotifyWebhook, &x.Version, &x.CreatedBy, &c, &u, &x.DiagnosticCodes, &x.TenantID); err != nil {
			return nil, err
		}
		x.CreatedAt = c.UTC().Format(time.RFC3339Nano)
		x.UpdatedAt = u.UTC().Format(time.RFC3339Nano)
		result = append(result, x)
	}
	return result, rows.Err()
}

func (s *PostgresStore) SaveAlertRule(ctx context.Context, x domain.AlertRule) (domain.AlertRule, error) {
	x.TenantID = domain.WriteTenant(ctx)
	now := time.Now().UTC()
	if x.Namespaces == nil {
		x.Namespaces = []string{}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return x, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if x.ID == "" {
		x.ID = fmt.Sprintf("rule-%d", now.UnixNano())
		x.Version = 1
		x.CreatedAt = now.Format(time.RFC3339Nano)
		_, err = tx.Exec(ctx, `INSERT INTO alert_rules (id,name,rule_type,namespaces,enabled,threshold_minutes,threshold_value,minimum_retries,severity,notify_webhook,current_version,created_by,created_at,updated_at,diagnostic_codes,tenant_id) VALUES ($1,$2,$3,COALESCE($4::text[], '{}'::text[]),$5,$6,$7,$8,$9,$10,1,$11,$12,$12,COALESCE($13::text[], '{}'::text[]),$14)`, x.ID, x.Name, x.Type, x.Namespaces, x.Enabled, x.ThresholdMinutes, x.ThresholdValue, x.MinimumRetries, x.Severity, x.NotifyWebhook, x.CreatedBy, now, x.DiagnosticCodes, x.TenantID)
		if err != nil {
			return x, err
		}
	} else {
		var c time.Time
		err = tx.QueryRow(ctx, `UPDATE alert_rules SET name=$2,rule_type=$3,namespaces=COALESCE($4::text[], '{}'::text[]),enabled=$5,threshold_minutes=$6,threshold_value=$7,minimum_retries=$8,severity=$9,notify_webhook=$10,current_version=current_version+1,updated_at=$11,diagnostic_codes=COALESCE($12::text[], '{}'::text[]) WHERE id=$1 AND ($13='' OR tenant_id=$13) RETURNING created_at,current_version,tenant_id`, x.ID, x.Name, x.Type, x.Namespaces, x.Enabled, x.ThresholdMinutes, x.ThresholdValue, x.MinimumRetries, x.Severity, x.NotifyWebhook, now, x.DiagnosticCodes, domain.TenantScope(ctx)).Scan(&c, &x.Version, &x.TenantID)
		if err != nil {
			return x, err
		}
		x.CreatedAt = c.UTC().Format(time.RFC3339Nano)
	}
	x.UpdatedAt = now.Format(time.RFC3339Nano)
	snapshot, err := json.Marshal(x)
	if err != nil {
		return x, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO alert_rule_versions (rule_id,version,snapshot,created_by,created_at) VALUES ($1,$2,$3,$4,$5)`, x.ID, x.Version, snapshot, x.CreatedBy, now); err != nil {
		return x, fmt.Errorf("save alert rule version: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return x, err
	}
	return x, nil
}

func (s *PostgresStore) DeleteAlertRule(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM alert_rules WHERE id=$1 AND ($2='' OR tenant_id=$2)`, id, domain.TenantScope(ctx))
	return err
}

func (s *PostgresStore) UpsertAlert(ctx context.Context, x domain.Alert) (domain.Alert, bool, error) {
	now := time.Now().UTC()
	evidence, _ := json.Marshal(x.Evidence)
	var firstSeenAt, lastSeenAt time.Time
	var persistedStatus string
	var created bool
	err := s.pool.QueryRow(ctx, `INSERT INTO application_alerts (id,rule_id,rule_name,namespace,application_name,fingerprint,severity,status,summary,evidence,confidence,recommendation,first_seen_at,last_seen_at,tenant_id) VALUES ($1,$2,$3,$4,$5,$6,$7,'active',$8,$9,$10,$11,$12,$12,COALESCE((SELECT tenant_id FROM alert_rules WHERE id=$2),'default')) ON CONFLICT (rule_id,namespace,application_name,fingerprint) DO UPDATE SET rule_name=EXCLUDED.rule_name,severity=EXCLUDED.severity,summary=EXCLUDED.summary,evidence=EXCLUDED.evidence,confidence=EXCLUDED.confidence,recommendation=EXCLUDED.recommendation,last_seen_at=EXCLUDED.last_seen_at,status=CASE WHEN application_alerts.status='recovered' OR (application_alerts.status='silenced' AND application_alerts.silenced_until < now()) THEN 'active' ELSE application_alerts.status END,recovered_at=NULL RETURNING first_seen_at,last_seen_at,status,first_seen_at=last_seen_at`, x.ID, x.RuleID, x.RuleName, x.Namespace, x.ApplicationName, x.Fingerprint, x.Severity, x.Summary, evidence, x.Confidence, x.Recommendation, now).Scan(&firstSeenAt, &lastSeenAt, &persistedStatus, &created)
	if err != nil {
		return x, false, err
	}
	x.FirstSeenAt = firstSeenAt.UTC().Format(time.RFC3339Nano)
	x.LastSeenAt = lastSeenAt.UTC().Format(time.RFC3339Nano)
	x.Status = persistedStatus
	return x, created, nil
}

func (s *PostgresStore) ResolveInactiveAlerts(ctx context.Context, activeIDs []string) error {
	_, err := s.pool.Exec(ctx, `UPDATE application_alerts SET status='recovered',recovered_at=now() WHERE status IN ('active','acknowledged','silenced') AND NOT (id=ANY(COALESCE($1::text[], '{}'::text[]))) AND ($2='' OR tenant_id=$2)`, activeIDs, domain.TenantScope(ctx))
	return err
}

func (s *PostgresStore) ListAlerts(ctx context.Context, namespaces []string) ([]domain.Alert, error) {
	rows, err := s.pool.Query(ctx, `SELECT id,rule_id,rule_name,namespace,application_name,fingerprint,severity,status,summary,evidence,confidence,recommendation,first_seen_at,last_seen_at,acknowledged_by,acknowledged_at,silenced_until,recovered_at FROM application_alerts WHERE (COALESCE(cardinality($1::text[]),0)=0 OR namespace=ANY($1)) AND ($2='' OR tenant_id=$2) AND ($2='' OR NOT EXISTS(SELECT 1 FROM workflow_resources r WHERE r.namespace=application_alerts.namespace AND r.application_name=application_alerts.application_name AND r.tenant_id<>$2)) ORDER BY CASE WHEN status='active' THEN 0 WHEN status='acknowledged' THEN 1 ELSE 2 END,last_seen_at DESC`, namespaces, domain.TenantScope(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Alert{}
	for rows.Next() {
		var x domain.Alert
		var ev []byte
		var first, last time.Time
		var ack, sil, rec *time.Time
		if err := rows.Scan(&x.ID, &x.RuleID, &x.RuleName, &x.Namespace, &x.ApplicationName, &x.Fingerprint, &x.Severity, &x.Status, &x.Summary, &ev, &x.Confidence, &x.Recommendation, &first, &last, &x.AcknowledgedBy, &ack, &sil, &rec); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(ev, &x.Evidence)
		x.FirstSeenAt = first.UTC().Format(time.RFC3339Nano)
		x.LastSeenAt = last.UTC().Format(time.RFC3339Nano)
		if ack != nil {
			x.AcknowledgedAt = ack.UTC().Format(time.RFC3339Nano)
		}
		if sil != nil {
			x.SilencedUntil = sil.UTC().Format(time.RFC3339Nano)
		}
		if rec != nil {
			x.RecoveredAt = rec.UTC().Format(time.RFC3339Nano)
		}
		result = append(result, x)
	}
	return result, rows.Err()
}

func (s *PostgresStore) UpdateAlertStatus(ctx context.Context, id, status, operator string, silencedUntil *time.Time, namespaces []string) error {
	result, err := s.pool.Exec(ctx, `UPDATE application_alerts SET status=$2,acknowledged_by=CASE WHEN $2='acknowledged' THEN $3 ELSE acknowledged_by END,acknowledged_at=CASE WHEN $2='acknowledged' THEN now() ELSE acknowledged_at END,silenced_until=CASE WHEN $2='silenced' THEN $4 ELSE silenced_until END WHERE id=$1 AND (COALESCE(cardinality($5::text[]),0)=0 OR namespace=ANY($5)) AND ($6='' OR tenant_id=$6) AND ($6='' OR NOT EXISTS(SELECT 1 FROM workflow_resources r WHERE r.namespace=application_alerts.namespace AND r.application_name=application_alerts.application_name AND r.tenant_id<>$6))`, id, status, operator, silencedUntil, namespaces, domain.TenantScope(ctx))
	if err == nil && result.RowsAffected() == 0 {
		return ErrAlertNotFound
	}
	return err
}

func (s *PostgresStore) ListFailureFingerprints(ctx context.Context, namespaces []string) ([]domain.FailureFingerprint, error) {
	rows, err := s.pool.Query(ctx, `SELECT COALESCE(d->>'code','UNKNOWN'),COUNT(*),MAX(COALESCE(finished_at,last_seen_at)),(array_agg(application_name ORDER BY last_seen_at DESC))[1],(array_agg(namespace ORDER BY last_seen_at DESC))[1],COALESCE((array_agg(d->>'severity' ORDER BY last_seen_at DESC))[1],'warning'),COALESCE((array_agg(d->>'recommendation' ORDER BY last_seen_at DESC))[1],'') FROM spark_application_history h CROSS JOIN LATERAL jsonb_array_elements(diagnosis) d WHERE (COALESCE(cardinality($1::text[]),0)=0 OR namespace=ANY($1)) AND ($2='' OR h.tenant_id='' OR h.tenant_id=$2) GROUP BY d->>'code' ORDER BY COUNT(*) DESC`, namespaces, domain.TenantScope(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.FailureFingerprint{}
	for rows.Next() {
		var x domain.FailureFingerprint
		var at time.Time
		if err := rows.Scan(&x.Code, &x.Count, &at, &x.SampleApp, &x.Namespace, &x.Severity, &x.Recommendation); err != nil {
			return nil, err
		}
		x.Fingerprint = x.Code
		x.LastSeenAt = at.UTC().Format(time.RFC3339Nano)
		result = append(result, x)
	}
	return result, rows.Err()
}

func (s *PostgresStore) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }
func (s *PostgresStore) Close()                         { s.pool.Close() }
