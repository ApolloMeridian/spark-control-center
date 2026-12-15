package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"spark-control-center/backend/internal/domain"
)

type Config struct {
	Features                map[string]bool
	PublicURL               string
	APIPrefix               string
	ObjectStorageEnabled    bool
	ObjectStorageURL        string
	ObjectStorageSigningKey string
	SQLEnabled              bool
	SQLURL                  string
	SQLSigningKey           string
	WorkflowsEnabled        bool
	SchedulerEnabled        bool
	SchedulerInterval       time.Duration
	WorkflowTimeZone        string
	WorkflowMaxNodes        int
	WorkflowMaxRuns         int
	WorkflowMaxTasks        int
	WorkflowCatchupLimit    int
	HTTPAddr                string
	ClusterName             string
	Namespaces              []string
	SparkAPIVersion         string
	KubernetesAPIURL        string
	KubernetesToken         string
	KubernetesCAFile        string
	KubernetesTimeout       time.Duration
	PrometheusURL           string
	PrometheusTimeout       time.Duration
	MetricsLookback         time.Duration
	MetricsQueryStep        time.Duration
	MetricsCPURateWindow    time.Duration
	OverviewRetentionDays   int
	OverviewSQLNamespace    string
	OverviewPoolsEnabled    bool
	OverviewAllPods         bool
	OverviewVirtualBudget   *domain.ResourceAmount
	OverviewVirtualLabels   []map[string]string
	OverviewDetectVirtual   bool
	OverviewFixedLabels     map[string]string
	OverviewElasticLabels   []map[string]string
	HistoryDefaultDays      int
	LokiURL                 string
	LokiTimeout             time.Duration
	LokiMaxEntries          int
	DatabaseURL             string
	DatabaseHost            string
	DatabasePort            int
	DatabaseName            string
	DatabaseSSLMode         string
	DatabaseUsername        string
	DatabasePassword        string
	DatabaseMaxOpenConns    int32
	AuthMode                string
	AuthSessionTTL          time.Duration
	AuthBCryptCost          int
	InitialAdminUsername    string
	InitialAdminPassword    string
	InitialAdminName        string
	OIDCEnabled             bool
	OIDCIssuerURL           string
	OIDCClientID            string
	OIDCClientSecret        string
	OIDCScopes              []string
	OIDCGroupsClaim         string
	OIDCAdminGroups         []string
	OIDCUsernameClaim       string
	OIDCAutoCreate          bool
	OIDCRedirectURL         string
	OIDCStateTTL            time.Duration
	OIDCCAFile              string
	AlertEvaluationInterval time.Duration
	AlertWebhookURL         string
	AlertWebhookTimeout     time.Duration
}

func Load() (Config, error) {
	cfg := Config{
		PublicURL:               strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_URL")), "/"),
		APIPrefix:               env("EXTERNAL_API_PREFIX", "/api"),
		ObjectStorageEnabled:    boolEnv("OBJECT_STORAGE_ENABLED", false),
		ObjectStorageURL:        strings.TrimRight(os.Getenv("OBJECT_STORAGE_URL"), "/"),
		ObjectStorageSigningKey: os.Getenv("OBJECT_STORAGE_SIGNING_KEY"),
		SQLEnabled:              boolEnv("SQL_ENABLED", false),
		SQLURL:                  strings.TrimRight(os.Getenv("SQL_URL"), "/"),
		SQLSigningKey:           os.Getenv("SQL_SIGNING_KEY"),
		WorkflowsEnabled:        boolEnv("WORKFLOWS_ENABLED", true),
		SchedulerEnabled:        boolEnv("WORKFLOW_SCHEDULER_ENABLED", true),
		SchedulerInterval:       durationEnv("WORKFLOW_SCHEDULER_INTERVAL", 5*time.Second),
		WorkflowTimeZone:        env("WORKFLOW_TIMEZONE", "Asia/Shanghai"),
		WorkflowMaxNodes:        intEnv("WORKFLOW_MAX_NODES", 50),
		WorkflowMaxRuns:         intEnv("WORKFLOW_MAX_ACTIVE_RUNS", 20),
		WorkflowMaxTasks:        intEnv("WORKFLOW_MAX_ACTIVE_TASKS", 50),
		WorkflowCatchupLimit:    intEnv("WORKFLOW_MAX_CATCHUP_RUNS", 20),
		HTTPAddr:                env("HTTP_ADDR", ":8081"),
		ClusterName:             env("KUBERNETES_CLUSTER_NAME", "kubernetes"),
		Namespaces:              splitCSV(env("WATCH_NAMESPACES", "spark")),
		SparkAPIVersion:         env("SPARKAPPLICATION_API_VERSION", "sparkoperator.k8s.io/v1beta2"),
		KubernetesAPIURL:        strings.TrimRight(os.Getenv("KUBERNETES_API_URL"), "/"),
		KubernetesToken:         os.Getenv("KUBERNETES_BEARER_TOKEN"),
		KubernetesCAFile:        env("KUBERNETES_CA_FILE", "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt"),
		KubernetesTimeout:       durationEnv("KUBERNETES_REQUEST_TIMEOUT", 15*time.Second),
		PrometheusURL:           strings.TrimRight(env("PROMETHEUS_URL", "http://prometheus-server.prometheus.svc:80"), "/"),
		PrometheusTimeout:       durationEnv("PROMETHEUS_QUERY_TIMEOUT", 15*time.Second),
		MetricsLookback:         durationEnv("PROMETHEUS_LOOKBACK", time.Hour),
		MetricsQueryStep:        durationEnv("PROMETHEUS_QUERY_STEP", 15*time.Second),
		MetricsCPURateWindow:    durationEnv("PROMETHEUS_CPU_RATE_WINDOW", time.Minute),
		OverviewRetentionDays:   intEnv("OVERVIEW_RETENTION_DAYS", 30),
		OverviewSQLNamespace:    os.Getenv("OVERVIEW_SQL_ENGINE_NAMESPACE"),
		OverviewPoolsEnabled:    boolEnv("OVERVIEW_RESOURCE_POOLS_ENABLED", true),
		OverviewAllPods:         boolEnv("OVERVIEW_INCLUDE_ALL_PODS", false),
		OverviewDetectVirtual:   boolEnv("OVERVIEW_AUTO_DETECT_VIRTUAL_NODES", true),
		HistoryDefaultDays:      intEnv("HISTORY_DEFAULT_DAYS", 7),
		LokiURL:                 strings.TrimRight(os.Getenv("LOKI_URL"), "/"),
		LokiTimeout:             durationEnv("LOKI_QUERY_TIMEOUT", 15*time.Second),
		LokiMaxEntries:          intEnv("LOKI_MAX_ENTRIES", 5000),
		DatabaseURL:             os.Getenv("DATABASE_URL"),
		DatabaseHost:            env("DATABASE_HOST", "spark-postgres.spark-console.svc"),
		DatabasePort:            intEnv("DATABASE_PORT", 5432),
		DatabaseName:            env("DATABASE_NAME", "spark_console_db"),
		DatabaseSSLMode:         env("DATABASE_SSLMODE", "disable"),
		DatabaseUsername:        os.Getenv("DATABASE_USERNAME"),
		DatabasePassword:        os.Getenv("DATABASE_PASSWORD"),
		DatabaseMaxOpenConns:    int32(intEnv("DATABASE_MAX_OPEN_CONNECTIONS", 20)),
		AuthMode:                strings.ToLower(env("AUTH_MODE", "local")),
		AuthSessionTTL:          durationEnv("AUTH_SESSION_TTL", 8*time.Hour),
		AuthBCryptCost:          intEnv("AUTH_BCRYPT_COST", 12),
		InitialAdminUsername:    strings.TrimSpace(env("AUTH_INITIAL_ADMIN_USERNAME", "admin")),
		InitialAdminPassword:    os.Getenv("AUTH_INITIAL_ADMIN_PASSWORD"),
		InitialAdminName:        strings.TrimSpace(env("AUTH_INITIAL_ADMIN_DISPLAY_NAME", "Initial Administrator")),
		OIDCEnabled:             boolEnv("OIDC_ENABLED", false),
		OIDCIssuerURL:           strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_ISSUER_URL")), "/"),
		OIDCClientID:            strings.TrimSpace(os.Getenv("OIDC_CLIENT_ID")),
		OIDCClientSecret:        os.Getenv("OIDC_CLIENT_SECRET"),
		OIDCScopes:              splitCSV(env("OIDC_SCOPES", "openid,profile,email,groups")),
		OIDCGroupsClaim:         env("OIDC_GROUPS_CLAIM", "groups"),
		OIDCAdminGroups:         splitCSV(os.Getenv("OIDC_ADMIN_GROUPS")),
		OIDCUsernameClaim:       env("OIDC_USERNAME_CLAIM", "preferred_username"),
		OIDCAutoCreate:          boolEnv("OIDC_AUTO_CREATE", true),
		OIDCRedirectURL:         strings.TrimSpace(os.Getenv("OIDC_REDIRECT_URL")),
		OIDCStateTTL:            durationEnv("OIDC_STATE_TTL", 10*time.Minute),
		OIDCCAFile:              strings.TrimSpace(os.Getenv("OIDC_CA_FILE")),
		AlertEvaluationInterval: durationEnv("ALERT_EVALUATION_INTERVAL", time.Minute),
		AlertWebhookURL:         strings.TrimSpace(os.Getenv("ALERT_WEBHOOK_URL")),
		AlertWebhookTimeout:     durationEnv("ALERT_WEBHOOK_TIMEOUT", 10*time.Second),
	}
	if err := json.Unmarshal([]byte(env("CONSOLE_FEATURES", "{}")), &cfg.Features); err != nil {
		return Config{}, fmt.Errorf("invalid CONSOLE_FEATURES: %w", err)
	}
	if err := json.Unmarshal([]byte(env("OVERVIEW_FIXED_NODE_LABELS", "{}")), &cfg.OverviewFixedLabels); err != nil {
		return Config{}, fmt.Errorf("OVERVIEW_FIXED_NODE_LABELS must be a JSON object of label strings: %w", err)
	}
	if err := json.Unmarshal([]byte(env("OVERVIEW_ELASTIC_NODE_LABELS", "[]")), &cfg.OverviewElasticLabels); err != nil {
		return Config{}, fmt.Errorf("OVERVIEW_ELASTIC_NODE_LABELS must be a JSON array of label objects: %w", err)
	}
	if cfg.OverviewRetentionDays < 1 || cfg.OverviewRetentionDays > 365 {
		return Config{}, fmt.Errorf("invalid OVERVIEW_RETENTION_DAYS")
	}
	if err := json.Unmarshal([]byte(env("OVERVIEW_VIRTUAL_NODE_LABELS", "[]")), &cfg.OverviewVirtualLabels); err != nil {
		return Config{}, fmt.Errorf("invalid OVERVIEW_VIRTUAL_NODE_LABELS: %w", err)
	}
	for _, labels := range cfg.OverviewVirtualLabels {
		if len(labels) == 0 {
			return Config{}, fmt.Errorf("OVERVIEW_VIRTUAL_NODE_LABELS entries must contain at least one label")
		}
	}
	if err := json.Unmarshal([]byte(env("OVERVIEW_VIRTUAL_ALLOCATABLE", "null")), &cfg.OverviewVirtualBudget); err != nil ||
		(cfg.OverviewVirtualBudget != nil && (cfg.OverviewVirtualBudget.CPU <= 0 || cfg.OverviewVirtualBudget.MemoryGiB <= 0)) {
		return Config{}, fmt.Errorf("OVERVIEW_VIRTUAL_ALLOCATABLE requires positive cpu and memoryGiB")
	}
	for _, labels := range cfg.OverviewElasticLabels {
		if len(labels) == 0 {
			return Config{}, fmt.Errorf("OVERVIEW_ELASTIC_NODE_LABELS entries must contain at least one label")
		}
	}
	if len(cfg.Namespaces) == 0 {
		return Config{}, fmt.Errorf("WATCH_NAMESPACES must contain at least one namespace")
	}
	if cfg.PublicURL != "" {
		u, err := url.Parse(cfg.PublicURL)
		if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
			return Config{}, fmt.Errorf("PUBLIC_URL must be an http(s) origin without a path")
		}
	}
	if !validAPIPrefix(cfg.APIPrefix) {
		return Config{}, fmt.Errorf("EXTERNAL_API_PREFIX must contain only slash-separated alphanumeric, underscore or hyphen segments")
	}
	if cfg.ObjectStorageEnabled {
		u, err := url.Parse(cfg.ObjectStorageURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || len(cfg.ObjectStorageSigningKey) < 32 {
			return Config{}, fmt.Errorf("object storage requires an http(s) service URL and a signing key of at least 32 bytes")
		}
	}
	if cfg.SQLEnabled {
		u, err := url.Parse(cfg.SQLURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || len(cfg.SQLSigningKey) < 32 {
			return Config{}, fmt.Errorf("SQL requires an http(s) service URL and a signing key of at least 32 bytes")
		}
	}
	if cfg.SchedulerInterval < time.Second {
		return Config{}, fmt.Errorf("WORKFLOW_SCHEDULER_INTERVAL must be at least 1s")
	}
	if _, err := time.LoadLocation(cfg.WorkflowTimeZone); err != nil {
		return Config{}, fmt.Errorf("invalid WORKFLOW_TIMEZONE")
	}
	if cfg.WorkflowMaxNodes < 1 || cfg.WorkflowMaxNodes > 100 || cfg.WorkflowMaxRuns < 1 || cfg.WorkflowMaxRuns > 100 || cfg.WorkflowMaxTasks < 1 || cfg.WorkflowMaxTasks > 1000 || cfg.WorkflowCatchupLimit < 1 || cfg.WorkflowCatchupLimit > 200 {
		return Config{}, fmt.Errorf("workflow limits are outside supported bounds")
	}
	if cfg.MetricsQueryStep <= 0 || cfg.MetricsCPURateWindow <= 0 || cfg.MetricsLookback <= 0 {
		return Config{}, fmt.Errorf("Prometheus lookback, query step, and CPU rate window must be positive durations")
	}
	if cfg.HistoryDefaultDays <= 0 {
		return Config{}, fmt.Errorf("HISTORY_DEFAULT_DAYS must be positive")
	}
	if cfg.LokiTimeout <= 0 || cfg.LokiMaxEntries <= 0 {
		return Config{}, fmt.Errorf("Loki query timeout and max entries must be positive")
	}
	if cfg.AlertEvaluationInterval <= 0 || cfg.AlertWebhookTimeout <= 0 {
		return Config{}, fmt.Errorf("alert evaluation interval and webhook timeout must be positive")
	}
	if cfg.AlertWebhookURL != "" {
		parsed, err := url.Parse(cfg.AlertWebhookURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return Config{}, fmt.Errorf("ALERT_WEBHOOK_URL must be an absolute http or https URL")
		}
	}
	if cfg.DatabaseURL == "" && (cfg.DatabaseUsername == "" || cfg.DatabasePassword == "") {
		return Config{}, fmt.Errorf("DATABASE_USERNAME and DATABASE_PASSWORD are required when DATABASE_URL is empty")
	}
	if cfg.AuthMode != "local" && cfg.AuthMode != "oidc" {
		return Config{}, fmt.Errorf("AUTH_MODE must be local or oidc")
	}
	if cfg.AuthSessionTTL <= 0 {
		return Config{}, fmt.Errorf("AUTH_SESSION_TTL must be positive")
	}
	if cfg.AuthBCryptCost < 10 || cfg.AuthBCryptCost > 15 {
		return Config{}, fmt.Errorf("AUTH_BCRYPT_COST must be between 10 and 15")
	}
	if cfg.AuthMode == "local" && (cfg.InitialAdminUsername == "" || cfg.InitialAdminPassword == "") {
		return Config{}, fmt.Errorf("AUTH_INITIAL_ADMIN_USERNAME and AUTH_INITIAL_ADMIN_PASSWORD are required")
	}
	if cfg.AuthMode == "oidc" && !cfg.OIDCEnabled {
		return Config{}, fmt.Errorf("OIDC_ENABLED must be true when AUTH_MODE=oidc")
	}
	if cfg.OIDCEnabled {
		u, err := url.Parse(cfg.OIDCRedirectURL)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || (u.Scheme != "https" && u.Scheme != "http") {
			return Config{}, fmt.Errorf("OIDC_REDIRECT_URL must be an explicit absolute http(s) callback URL")
		}
		if cfg.OIDCIssuerURL == "" || cfg.OIDCClientID == "" || cfg.OIDCClientSecret == "" {
			return Config{}, fmt.Errorf("OIDC_ISSUER_URL, OIDC_CLIENT_ID, and OIDC_CLIENT_SECRET are required when OIDC_ENABLED=true")
		}
		if cfg.OIDCUsernameClaim == "" || cfg.OIDCGroupsClaim == "" || cfg.OIDCStateTTL <= 0 {
			return Config{}, fmt.Errorf("OIDC username claim, groups claim, and state TTL must be configured")
		}
		if !contains(cfg.OIDCScopes, "openid") {
			return Config{}, fmt.Errorf("OIDC_SCOPES must include openid")
		}
	}
	if cfg.KubernetesAPIURL == "" {
		host := os.Getenv("KUBERNETES_SERVICE_HOST")
		port := env("KUBERNETES_SERVICE_PORT_HTTPS", "443")
		if host == "" {
			return Config{}, fmt.Errorf("KUBERNETES_SERVICE_HOST or KUBERNETES_API_URL is required")
		}
		cfg.KubernetesAPIURL = "https://" + host + ":" + port
	}
	return cfg, nil
}

func validAPIPrefix(value string) bool {
	if value == "" {
		return true
	}
	if !strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") {
		return false
	}
	for _, part := range strings.Split(value[1:], "/") {
		if part == "" {
			return false
		}
		for _, c := range part {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
				return false
			}
		}
	}
	return true
}

func (c Config) PostgresDSN() string {
	if c.DatabaseURL != "" {
		return c.DatabaseURL
	}
	dsn := &url.URL{
		Scheme: "postgres", User: url.UserPassword(c.DatabaseUsername, c.DatabasePassword),
		Host: net.JoinHostPort(c.DatabaseHost, strconv.Itoa(c.DatabasePort)), Path: "/" + c.DatabaseName,
	}
	query := dsn.Query()
	query.Set("sslmode", c.DatabaseSSLMode)
	dsn.RawQuery = query.Encode()
	return dsn.String()
}

func (c Config) NamespaceAllowed(namespace string) bool {
	for _, allowed := range c.Namespaces {
		if namespace == allowed {
			return true
		}
	}
	return false
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func splitCSV(value string) []string {
	seen := map[string]bool{}
	result := make([]string, 0)
	for _, raw := range strings.Split(value, ",") {
		item := strings.TrimSpace(raw)
		if item != "" && !seen[item] {
			seen[item] = true
			result = append(result, item)
		}
	}
	return result
}

func intEnv(key string, fallback int) int {
	value, err := strconv.Atoi(env(key, strconv.Itoa(fallback)))
	if err != nil {
		return fallback
	}
	return value
}

func boolEnv(key string, fallback bool) bool {
	value, err := strconv.ParseBool(env(key, strconv.FormatBool(fallback)))
	if err != nil {
		return fallback
	}
	return value
}

func durationEnv(key string, fallback time.Duration) time.Duration {
	value, err := time.ParseDuration(env(key, fallback.String()))
	if err != nil {
		return fallback
	}
	return value
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (c Config) Feature(name string) bool {
	v, set := c.Features[name]
	if !set && name == "delete" {
		return c.Feature("kill")
	}
	return !set || v
}
