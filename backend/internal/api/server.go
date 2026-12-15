package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"spark-control-center/backend/internal/config"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/localauth"
	"spark-control-center/backend/internal/oidcauth"
	"spark-control-center/backend/internal/service"
	"spark-control-center/backend/internal/workflow"
)

type ApplicationService interface {
	Ready(context.Context) error
	ListApplications(context.Context) ([]domain.SparkApplication, error)
	ListApplicationsForNamespaces(context.Context, []string) ([]domain.SparkApplication, error)
	GetApplication(context.Context, string, string) (domain.SparkApplication, error)
	GetApplicationMetrics(context.Context, string, string, time.Time, time.Time) ([]domain.MetricPoint, error)
	SubmitApplication(context.Context, string, string, string) (domain.SparkApplication, error)
	DryRunApplication(context.Context, string, string, string) (domain.ManifestPreview, error)
	PrepareApplication(context.Context, string, string, string) (domain.ManifestPreview, error)
	SparkUIProxyTarget(context.Context, string, string) (string, error)
	GetExecutorLogs(context.Context, string, string, string, time.Time, time.Time, string, int) ([]domain.LogEntry, error)
	Summary(context.Context, time.Time, time.Time) (domain.DashboardSummary, error)
	SummaryForNamespaces(context.Context, time.Time, time.Time, []string) (domain.DashboardSummary, error)
	KillApplication(context.Context, string, string, string, string) (domain.OperationAudit, error)
	DeleteApplication(context.Context, string, string, string, string) (domain.OperationAudit, error)
	PurgeApplicationHistory(context.Context, string, string, string, string) (domain.OperationAudit, error)
	ListAudit(context.Context) ([]domain.OperationAudit, error)
	Subscribe(context.Context, []string) <-chan domain.ApplicationChange
}

type ManagementService interface {
	ListTemplates(context.Context, []string, bool) ([]domain.ApplicationTemplate, error)
	GetTemplate(context.Context, string) (domain.ApplicationTemplate, error)
	SaveTemplate(context.Context, domain.ApplicationTemplate, string) (domain.ApplicationTemplate, error)
	CopyTemplate(context.Context, string, string, string) (domain.ApplicationTemplate, error)
	DeleteTemplate(context.Context, string) error
	RenderTemplate(context.Context, string, map[string]string) (domain.ManifestPreview, error)
	SetFavorite(context.Context, string, string, string, bool) error
	ListFavorites(context.Context, string) ([]domain.ApplicationFavorite, error)
	BatchPreview(context.Context, string, []domain.BatchActionItem) ([]domain.BatchActionItem, error)
	BatchExecute(context.Context, string, string, string, []domain.BatchActionItem) (domain.BatchActionResult, error)
	ListAlertRules(context.Context, []string) ([]domain.AlertRule, error)
	SaveAlertRule(context.Context, domain.AlertRule, string) (domain.AlertRule, error)
	DeleteAlertRule(context.Context, string) error
	ListAlerts(context.Context, []string) ([]domain.Alert, error)
	UpdateAlertStatus(context.Context, string, string, string, *time.Time, []string) error
	ListFailureFingerprints(context.Context, []string) ([]domain.FailureFingerprint, error)
}

type Server struct {
	flows         *workflow.Service
	config        config.Config
	service       ApplicationService
	auth          *localauth.Service
	oidc          *oidcauth.Service
	logger        *slog.Logger
	requests      atomic.Uint64
	inFlight      atomic.Int64
	elapsedMicros atomic.Uint64
	errors        atomic.Uint64
	loginGate     authGate
}

func New(cfg config.Config, applicationService ApplicationService, authService *localauth.Service, oidcService *oidcauth.Service, logger *slog.Logger, workflows ...*workflow.Service) http.Handler {
	if cfg.APIPrefix == "" {
		cfg.APIPrefix = "/api"
	}
	server := &Server{config: cfg, service: applicationService, auth: authService, oidc: oidcService, logger: logger}
	if len(workflows) > 0 {
		server.flows = workflows[0]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", server.health)
	mux.HandleFunc("GET /readyz", server.ready)
	mux.HandleFunc("GET /metrics", server.metrics)
	mux.HandleFunc("GET /v1/auth/me", server.me)
	mux.HandleFunc("POST /v1/auth/login", server.login)
	mux.HandleFunc("POST /v1/auth/logout", server.logout)
	mux.HandleFunc("GET /v1/auth/oidc/login", server.oidcLogin)
	mux.HandleFunc("GET /v1/auth/oidc/callback", server.oidcCallback)
	mux.HandleFunc("GET /v1/profile", server.profile)
	mux.HandleFunc("PATCH /v1/profile", server.updateProfile)
	mux.HandleFunc("GET /v1/users", server.listUsers)
	mux.HandleFunc("POST /v1/users", server.createUser)
	mux.HandleFunc("PATCH /v1/users/{id}", server.updateUser)
	mux.HandleFunc("DELETE /v1/users/{id}", server.deleteUser)
	mux.HandleFunc("GET /v1/applications", server.listApplications)
	mux.HandleFunc("GET /v1/stream", server.applicationStream)
	mux.HandleFunc("GET /v1/dashboard/summary", server.summary)
	mux.HandleFunc("GET /v1/dashboard/capacity", server.capacity)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/applications/{name}", server.getApplication)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/applications/{name}/metrics", server.applicationMetrics)
	mux.HandleFunc("POST /v1/namespaces/{namespace}/applications", server.submitApplication)
	mux.HandleFunc("POST /v1/namespaces/{namespace}/applications/dry-run", server.dryRunApplication)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/applications/{name}/prepare", server.prepareApplication)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/applications/{name}/spark-ui", server.sparkUIProxy)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/applications/{name}/spark-ui/{path...}", server.sparkUIProxy)
	mux.HandleFunc("OPTIONS /v1/namespaces/{namespace}/applications/{name}/spark-ui/{path...}", server.sparkUIPreflight)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/applications/{name}/executors/{pod}/logs", server.executorLogs)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/applications/{name}/driver/logs", server.driverLogs)
	mux.HandleFunc("POST /v1/namespaces/{namespace}/applications/{name}/kill", server.killApplication)
	mux.HandleFunc("DELETE /v1/namespaces/{namespace}/applications/{name}", server.deleteApplication)
	mux.HandleFunc("DELETE /v1/namespaces/{namespace}/applications/{name}/history", server.purgeApplicationHistory)
	mux.HandleFunc("GET /v1/audit", server.listAudit)
	mux.HandleFunc("GET /v1/templates", server.listTemplates)
	mux.HandleFunc("POST /v1/templates", server.saveTemplate)
	mux.HandleFunc("GET /v1/templates/{id}", server.getTemplate)
	mux.HandleFunc("PATCH /v1/templates/{id}", server.saveTemplate)
	mux.HandleFunc("DELETE /v1/templates/{id}", server.deleteTemplate)
	mux.HandleFunc("POST /v1/templates/{id}/copy", server.copyTemplate)
	mux.HandleFunc("POST /v1/templates/{id}/render", server.renderTemplate)
	mux.HandleFunc("GET /v1/favorites", server.listFavorites)
	mux.HandleFunc("PUT /v1/namespaces/{namespace}/applications/{name}/favorite", server.setFavorite)
	mux.HandleFunc("POST /v1/applications/batch/preview", server.batchPreview)
	mux.HandleFunc("POST /v1/applications/batch/execute", server.batchExecute)
	mux.HandleFunc("GET /v1/alerts", server.listAlerts)
	mux.HandleFunc("PATCH /v1/alerts/{id}", server.updateAlert)
	mux.HandleFunc("GET /v1/alert-rules", server.listAlertRules)
	mux.HandleFunc("POST /v1/alert-rules", server.saveAlertRule)
	mux.HandleFunc("PATCH /v1/alert-rules/{id}", server.saveAlertRule)
	mux.HandleFunc("DELETE /v1/alert-rules/{id}", server.deleteAlertRule)
	mux.HandleFunc("GET /v1/diagnostics/fingerprints", server.listFingerprints)
	server.registerWorkflows(mux)
	mux.HandleFunc("/v1/object-storage/{path...}", server.objectStorageProxy)
	mux.HandleFunc("/v1/sql/{path...}", server.sqlProxy)
	return server.middleware(server.sameOrigin(server.authenticate(server.auditMutations(server.featureGate(mux)))))
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.service.Ready(ctx); err != nil {
		s.writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = fmt.Fprintf(w, "# HELP spark_control_center_http_requests_total Total HTTP requests.\n# TYPE spark_control_center_http_requests_total counter\nspark_control_center_http_requests_total %d\n", s.requests.Load())
	_, _ = fmt.Fprintf(w, "# HELP spark_control_center_http_errors_total Total HTTP 5xx responses.\n# TYPE spark_control_center_http_errors_total counter\nspark_control_center_http_errors_total %d\n", s.errors.Load())
	_, _ = fmt.Fprintf(w, "# TYPE spark_control_center_http_in_flight gauge\nspark_control_center_http_in_flight %d\n# TYPE spark_control_center_http_duration_seconds_total counter\nspark_control_center_http_duration_seconds_total %.6f\n", s.inFlight.Load(), float64(s.elapsedMicros.Load())/1e6)
	if s.flows != nil {
		if metrics, err := s.flows.Metrics(r.Context()); err == nil {
			_, _ = io.WriteString(w, metrics)
		}
	}
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, currentUser(r))
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.config.AuthMode != "local" {
		s.writeError(w, http.StatusNotFound, fmt.Errorf("local login is not enabled"))
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body"))
		return
	}
	if !s.loginGate.allow(r.RemoteAddr, strings.ToLower(strings.TrimSpace(body.Username))) {
		w.Header().Set("Retry-After", "60")
		s.writeError(w, 429, fmt.Errorf("too many authentication attempts"))
		return
	}
	if !s.loginGate.acquire() {
		w.Header().Set("Retry-After", "2")
		s.writeError(w, 429, fmt.Errorf("authentication capacity exceeded"))
		return
	}
	defer s.loginGate.release()
	if !s.checkSharedAuthBudget(w, r, body.Username) {
		return
	}
	user, token, expiresAt, err := s.auth.Login(r.Context(), body.Username, body.Password)
	if err != nil {
		s.writeAuthError(w, err)
		return
	}
	http.SetCookie(w, sessionCookie(r, token, expiresAt, int(time.Until(expiresAt).Seconds())))
	s.writeJSON(w, http.StatusOK, user)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie("spark-console-session")
	if cookie != nil {
		_ = s.auth.Logout(r.Context(), cookie.Value)
	}
	http.SetCookie(w, sessionCookie(r, "", time.Unix(1, 0), -1))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		s.writeError(w, http.StatusNotFound, fmt.Errorf("OIDC login is not enabled"))
		return
	}
	redirectURL := s.config.OIDCRedirectURL
	if redirectURL == "" {
		s.writeError(w, 503, fmt.Errorf("explicit OIDC redirect URL is required"))
		return
	}
	returnURL := safeReturnURL(r, r.URL.Query().Get("returnUrl"), "/overview")
	authorizationURL, err := s.oidc.Begin(r.Context(), redirectURL, returnURL)
	if err != nil {
		s.logger.Error("begin OIDC login", "error", err)
		s.redirectOIDCError(w, r, "login_start_failed")
		return
	}
	http.Redirect(w, r, authorizationURL, http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		s.writeError(w, http.StatusNotFound, fmt.Errorf("OIDC login is not enabled"))
		return
	}
	if providerError := strings.TrimSpace(r.URL.Query().Get("error")); providerError != "" {
		s.logger.Warn("OIDC provider rejected login", "error", providerError)
		s.redirectOIDCError(w, r, "provider_rejected")
		return
	}
	_, token, expiresAt, returnURL, err := s.oidc.Callback(r.Context(), r.URL.Query().Get("state"), r.URL.Query().Get("code"))
	if err != nil {
		s.logger.Warn("complete OIDC login", "error", err)
		s.redirectOIDCError(w, r, "login_failed")
		return
	}
	http.SetCookie(w, sessionCookie(r, token, expiresAt, int(time.Until(expiresAt).Seconds())))
	http.Redirect(w, r, safeReturnURL(r, returnURL, "/overview"), http.StatusFound)
}

func (s *Server) redirectOIDCError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/login?oidcError="+url.QueryEscape(code), http.StatusFound)
}

func externalBaseURL(r *http.Request) string {
	host := r.Host
	if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); forwarded != "" {
		host = forwarded
	}
	return requestScheme(r) + "://" + host
}

func (s *Server) listApplications(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("page") || r.URL.Query().Has("pageSize") {
		if query, ok := s.service.(interface {
			QueryApplications(context.Context, domain.ApplicationQuery) (domain.ApplicationList, error)
		}); ok {
			v := r.URL.Query()
			size := parsePositive(v.Get("pageSize"), 20)
			if size > 200 {
				size = 200
			}
			scope := v.Get("scope")
			var from, to time.Time
			switch scope {
			case "", "live":
			case "submitted", "failed":
				var err error
				from, to, err = s.historyRange(r)
				if err != nil {
					s.writeError(w, 400, err)
					return
				}
			default:
				s.writeError(w, 400, fmt.Errorf("invalid application scope"))
				return
			}
			result, err := query.QueryApplications(r.Context(), domain.ApplicationQuery{Scope: scope, From: from, To: to, Namespaces: currentUser(r).Namespaces, Namespace: v.Get("namespace"), Keyword: v.Get("keyword"), State: v.Get("state"), Owner: v.Get("owner"), Sort: v.Get("sort"), Direction: v.Get("direction"), Favorite: v.Get("favorite") == "true", UserID: currentUser(r).ID, Page: parsePositive(v.Get("page"), 1), PageSize: size})
			if err != nil {
				s.writeServiceError(w, err)
				return
			}
			s.writeJSON(w, 200, result)
			return
		}
	}
	apps, err := s.service.ListApplicationsForNamespaces(r.Context(), currentUser(r).Namespaces)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	filters := r.URL.Query()
	filtered := make([]domain.SparkApplication, 0, len(apps))
	for _, app := range apps {
		if matches(app, filters.Get("keyword"), filters.Get("state"), filters.Get("owner"), filters.Get("namespace")) {
			filtered = append(filtered, app)
		}
	}
	if filters.Get("favorite") == "true" {
		if value, ok := s.service.(ManagementService); ok {
			favorites, favoriteErr := value.ListFavorites(r.Context(), currentUser(r).ID)
			if favoriteErr != nil {
				s.writeServiceError(w, favoriteErr)
				return
			}
			set := map[string]bool{}
			for _, favorite := range favorites {
				set[favorite.Namespace+"/"+favorite.Application] = true
			}
			kept := filtered[:0]
			for _, app := range filtered {
				if set[app.Namespace+"/"+app.Name] {
					kept = append(kept, app)
				}
			}
			filtered = kept
		}
	}
	sortField := r.URL.Query().Get("sort")
	direction := strings.ToLower(r.URL.Query().Get("direction"))
	sort.SliceStable(filtered, func(i, j int) bool {
		var a, b string
		switch sortField {
		case "name":
			a, b = filtered[i].Name, filtered[j].Name
		case "owner":
			a, b = filtered[i].Owner, filtered[j].Owner
		case "state":
			a, b = filtered[i].State, filtered[j].State
		case "finishedAt":
			a, b = filtered[i].FinishedAt, filtered[j].FinishedAt
		default:
			a, b = filtered[i].CreatedAt, filtered[j].CreatedAt
		}
		if direction == "asc" {
			return a < b
		}
		return a > b
	})
	page, pageSize := parsePositive(r.URL.Query().Get("page"), 1), parsePositive(r.URL.Query().Get("pageSize"), 20)
	if pageSize > 200 {
		pageSize = 200
	}
	start := (page - 1) * pageSize
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	if r.URL.Query().Has("page") || r.URL.Query().Has("pageSize") {
		s.writeJSON(w, http.StatusOK, domain.ApplicationList{Items: filtered[start:end], Page: page, PageSize: pageSize, Total: len(filtered)})
		return
	}
	s.writeJSON(w, http.StatusOK, filtered)
}

func (s *Server) applicationStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.writeError(w, http.StatusInternalServerError, fmt.Errorf("streaming is not supported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	_ = controller.SetWriteDeadline(time.Now().Add(35 * time.Second))
	_, _ = io.WriteString(w, "event: ready\ndata: {}\n\n")
	flusher.Flush()
	changes := s.service.Subscribe(r.Context(), currentUser(r).Namespaces)
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	connectionLifetime := time.NewTimer(10 * time.Minute)
	defer connectionLifetime.Stop()
	for {
		_ = controller.SetWriteDeadline(time.Now().Add(35 * time.Second))
		select {
		case <-r.Context().Done():
			return
		case <-connectionLifetime.C:
			return
		case <-heartbeat.C:
			cookie, err := r.Cookie("spark-console-session")
			if err != nil {
				return
			}
			fresh, _, err := s.auth.Authenticate(r.Context(), cookie.Value)
			before, _ := json.Marshal(currentUser(r))
			after, _ := json.Marshal(fresh)
			if err != nil || !bytes.Equal(before, after) {
				return
			}
			_, _ = io.WriteString(w, ": heartbeat\n\n")
			flusher.Flush()
		case change, open := <-changes:
			if !open {
				return
			}
			if s.flows != nil {
				allowed, err := s.flows.ApplicationTenant(r.Context(), currentUser(r), change.Namespace, change.Name)
				if err != nil {
					return
				}
				if !allowed {
					continue
				}
			}
			data, _ := json.Marshal(change)
			_, _ = fmt.Fprintf(w, "event: application\ndata: %s\n\n", data)
			flusher.Flush()
		}
	}
}

func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.historyRange(r)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	namespaces := currentUser(r).Namespaces
	if ns := r.URL.Query().Get("namespace"); ns != "" {
		if !s.requireNamespace(w, currentUser(r), ns) {
			return
		}
		namespaces = []string{ns}
	}
	summary, err := s.service.SummaryForNamespaces(r.Context(), from, to, namespaces)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, summary)
}

func (s *Server) getApplication(w http.ResponseWriter, r *http.Request) {
	if !s.requireNamespace(w, currentUser(r), r.PathValue("namespace")) {
		return
	}
	var app domain.SparkApplication
	var err error
	section := r.URL.Query().Get("section")
	if lightweight, ok := s.service.(interface {
		ApplicationSection(context.Context, string, string, string) (domain.SparkApplication, error)
	}); ok && section != "" {
		switch section {
		case "summary", "events", "yaml":
		default:
			s.writeError(w, 400, fmt.Errorf("invalid section"))
			return
		}
		app, err = lightweight.ApplicationSection(r.Context(), r.PathValue("namespace"), r.PathValue("name"), section)
	} else {
		app, err = s.service.GetApplication(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	}
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, app)
}

func (s *Server) applicationMetrics(w http.ResponseWriter, r *http.Request) {
	if !s.requireNamespace(w, currentUser(r), r.PathValue("namespace")) {
		return
	}
	from, to, err := s.metricRange(r)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	points, err := s.service.GetApplicationMetrics(r.Context(), r.PathValue("namespace"), r.PathValue("name"), from, to)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, points)
}

func (s *Server) submitApplication(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "submit") {
		return
	}
	if !s.requireNamespace(w, principal, r.PathValue("namespace")) {
		return
	}
	var body struct {
		YAML string `json:"yaml"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body"))
		return
	}
	if strings.TrimSpace(body.YAML) == "" {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("yaml is required"))
		return
	}
	app, err := s.service.SubmitApplication(r.Context(), r.PathValue("namespace"), body.YAML, principal.Username)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, app)
}

func (s *Server) dryRunApplication(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "submit") || !s.requireNamespace(w, principal, r.PathValue("namespace")) {
		return
	}
	var body struct {
		YAML string `json:"yaml"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.YAML) == "" {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("yaml is required"))
		return
	}
	preview, err := s.service.DryRunApplication(r.Context(), r.PathValue("namespace"), body.YAML, principal.Username)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, preview)
}

func (s *Server) prepareApplication(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "submit") || !s.requireNamespace(w, principal, r.PathValue("namespace")) {
		return
	}
	preview, err := s.service.PrepareApplication(r.Context(), r.PathValue("namespace"), r.PathValue("name"), r.URL.Query().Get("mode"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, preview)
}

func (s *Server) sparkUIProxy(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	if !s.requireNamespace(w, currentUser(r), r.PathValue("namespace")) {
		return
	}
	targetValue, err := s.service.SparkUIProxyTarget(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	target, err := url.Parse(targetValue)
	if err != nil {
		s.writeError(w, http.StatusBadGateway, fmt.Errorf("invalid Spark UI target"))
		return
	}
	uiPath := r.PathValue("path")
	ticket, _, _, ticketPath := sparkUITicketPath(r.URL.Path)
	if ticket == "" {
		if !s.loginGate.allow(r.RemoteAddr, "spark-ui:"+currentUser(r).ID) {
			s.writeError(w, 429, fmt.Errorf("Spark UI session rate limited"))
			return
		}
		cookie, err := r.Cookie("spark-console-session")
		if err != nil {
			s.writeAuthError(w, localauth.ErrUnauthorized)
			return
		}
		ticket, err = s.auth.IssueSparkUITicket(r.Context(), cookie.Value, r.PathValue("namespace"), r.PathValue("name"))
		if err != nil {
			s.writeAuthError(w, err)
			return
		}
		root := strings.TrimSuffix(r.URL.Path, "/"+uiPath)
		if uiPath == "" {
			root = strings.TrimRight(r.URL.Path, "/")
		}
		location := s.config.APIPrefix + root + "/t/" + ticket + "/" + uiPath
		if r.URL.RawQuery != "" {
			location += "?" + r.URL.RawQuery
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, location, http.StatusFound)
		return
	}
	uiPath = ticketPath
	basePath := strings.TrimSuffix(r.URL.Path, "/"+r.PathValue("path"))
	if r.PathValue("path") == "" {
		basePath = strings.TrimSuffix(r.URL.Path, "/")
	}
	basePath += "/t/" + ticket
	externalPrefix := s.config.APIPrefix + basePath
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = sparkUITransport
	originalDirector := proxy.Director
	proxy.Director = func(request *http.Request) {
		originalDirector(request)
		request.URL.Path = "/" + uiPath
		request.URL.RawPath = ""
		request.Host = target.Host
		request.Header.Del("Cookie")
		request.Header.Del("Authorization")
		request.Header.Del("Origin")
		request.Header.Del("Accept-Encoding")
		request.Header.Set("X-Forwarded-Prefix", externalPrefix)
		request.Header.Set("X-Forwarded-Context", externalPrefix)
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		response.Header.Del("Set-Cookie")
		response.Header.Del("Access-Control-Allow-Origin")
		response.Header.Del("Access-Control-Allow-Credentials")
		response.Header.Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'self' data:; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; object-src 'none'; frame-src 'none'; base-uri 'self'; form-action 'none'; frame-ancestors 'self'")
		response.Header.Set("Referrer-Policy", "no-referrer")
		response.Header.Set("Cache-Control", "no-store")
		if r.Header.Get("Origin") == "null" {
			response.Header.Set("Access-Control-Allow-Origin", "null")
			response.Header.Set("Access-Control-Allow-Credentials", "true")
			response.Header.Add("Vary", "Origin")
		}
		if location := response.Header.Get("Location"); location != "" {
			response.Header.Set("Location", rewriteSparkUILocation(location, target, externalPrefix))
		}
		if !strings.Contains(response.Header.Get("Content-Type"), "text/html") {
			return nil
		}
		data, readErr := io.ReadAll(io.LimitReader(response.Body, (16<<20)+1))
		if readErr != nil {
			return readErr
		}
		_ = response.Body.Close()
		if len(data) > 16<<20 {
			return fmt.Errorf("Spark UI HTML exceeds response limit")
		}
		data = rewriteSparkUIHTML(data, target, externalPrefix)
		data = sparkUIBootstrap(data, externalPrefix)
		response.Body = io.NopCloser(bytes.NewReader(data))
		response.ContentLength = int64(len(data))
		response.Header.Set("Content-Length", strconv.Itoa(len(data)))
		return nil
	}
	proxy.ErrorHandler = func(writer http.ResponseWriter, _ *http.Request, proxyErr error) {
		s.logger.Warn("Spark UI proxy failed", "namespace", r.PathValue("namespace"), "application", r.PathValue("name"), "error", proxyErr)
		s.writeError(writer, http.StatusBadGateway, fmt.Errorf("Spark driver UI is unavailable"))
	}
	proxy.ServeHTTP(w, r)
}

func (s *Server) executorLogs(w http.ResponseWriter, r *http.Request) {
	if !s.requireNamespace(w, currentUser(r), r.PathValue("namespace")) {
		return
	}
	to := time.Now().UTC()
	from := to.Add(-time.Hour)
	var err error
	if value := strings.TrimSpace(r.URL.Query().Get("from")); value != "" {
		from, err = time.Parse(time.RFC3339, value)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, fmt.Errorf("invalid from timestamp; expected RFC3339"))
			return
		}
	}
	if value := strings.TrimSpace(r.URL.Query().Get("to")); value != "" {
		to, err = time.Parse(time.RFC3339, value)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, fmt.Errorf("invalid to timestamp; expected RFC3339"))
			return
		}
	}
	if !from.Before(to) {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("from timestamp must be before to timestamp"))
		return
	}
	direction := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("direction")))
	if direction == "" {
		direction = "backward"
	}
	if direction != "forward" && direction != "backward" {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("direction must be forward or backward"))
		return
	}
	limit := parseLimit(r, 2000)
	if limit > 5000 {
		limit = 5000
	}
	entries, err := s.service.GetExecutorLogs(r.Context(), r.PathValue("namespace"), r.PathValue("name"), r.PathValue("pod"), from.UTC(), to.UTC(), direction, limit)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, entries)
}

func rewriteSparkUILocation(location string, target *url.URL, externalPrefix string) string {
	reference, err := url.Parse(location)
	if err != nil {
		return location
	}
	if reference.Host != "" {
		if !strings.EqualFold(reference.Host, target.Host) {
			return location
		}
		path := reference.EscapedPath()
		if path == "" {
			path = "/"
		}
		rewritten := externalPrefix + path
		if reference.RawQuery != "" {
			rewritten += "?" + reference.RawQuery
		}
		if reference.Fragment != "" {
			rewritten += "#" + reference.Fragment
		}
		return rewritten
	}
	if strings.HasPrefix(location, "/") && location != externalPrefix && !strings.HasPrefix(location, externalPrefix+"/") {
		return externalPrefix + location
	}
	return location
}

func rewriteSparkUIHTML(data []byte, target *url.URL, externalPrefix string) []byte {
	const protectedDouble = "__SPARK_UI_PROXY_DOUBLE__"
	const protectedSingle = "__SPARK_UI_PROXY_SINGLE__"
	for _, attribute := range []string{"href", "src", "action"} {
		data = bytes.ReplaceAll(data, []byte(attribute+"=\""+externalPrefix+"/"), []byte(attribute+"=\""+protectedDouble))
		data = bytes.ReplaceAll(data, []byte(attribute+"='"+externalPrefix+"/"), []byte(attribute+"='"+protectedSingle))
		data = bytes.ReplaceAll(data, []byte(attribute+"=\"/"), []byte(attribute+"=\""+externalPrefix+"/"))
		data = bytes.ReplaceAll(data, []byte(attribute+"='/"), []byte(attribute+"='"+externalPrefix+"/"))
		data = bytes.ReplaceAll(data, []byte(attribute+"=\""+protectedDouble), []byte(attribute+"=\""+externalPrefix+"/"))
		data = bytes.ReplaceAll(data, []byte(attribute+"='"+protectedSingle), []byte(attribute+"='"+externalPrefix+"/"))
	}
	for _, internalBase := range []string{"http://" + target.Host, "https://" + target.Host, "//" + target.Host} {
		data = bytes.ReplaceAll(data, []byte(internalBase+"/"), []byte(externalPrefix+"/"))
		data = bytes.ReplaceAll(data, []byte(internalBase+"\""), []byte(externalPrefix+"\""))
		data = bytes.ReplaceAll(data, []byte(internalBase+"'"), []byte(externalPrefix+"'"))
	}
	return data
}

func (s *Server) killApplication(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "kill") {
		return
	}
	if !s.requireNamespace(w, principal, r.PathValue("namespace")) {
		return
	}
	reason, err := decodeOperationReason(w, r)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	audit, err := s.service.KillApplication(r.Context(), r.PathValue("namespace"), r.PathValue("name"), principal.Username, reason)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, audit)
}

func (s *Server) deleteApplication(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "delete") {
		return
	}
	if !s.requireNamespace(w, principal, r.PathValue("namespace")) {
		return
	}
	reason, err := decodeOperationReason(w, r)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	audit, err := s.service.DeleteApplication(r.Context(), r.PathValue("namespace"), r.PathValue("name"), principal.Username, reason)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, audit)
}

func (s *Server) purgeApplicationHistory(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	namespace := r.PathValue("namespace")
	if !s.requireAdmin(w, principal) || !s.requireNamespace(w, principal, namespace) {
		return
	}
	reason, err := decodeOperationReason(w, r)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	audit, err := s.service.PurgeApplicationHistory(r.Context(), namespace, r.PathValue("name"), principal.Username, reason)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, audit)
}

func decodeOperationReason(w http.ResponseWriter, r *http.Request) (string, error) {
	var body struct {
		Reason string `json:"reason"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("invalid JSON body")
	}
	return strings.TrimSpace(body.Reason), nil
}

func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	s.writeJSON(w, http.StatusOK, currentUser(r))
}

func (s *Server) updateProfile(w http.ResponseWriter, r *http.Request) {
	if !s.loginGate.allow(r.RemoteAddr, "profile:"+currentUser(r).ID) || !s.loginGate.acquire() {
		s.writeError(w, 429, fmt.Errorf("profile update rate limited"))
		return
	}
	defer s.loginGate.release()
	if !s.checkSharedAuthBudget(w, r, "profile:"+currentUser(r).ID) {
		return
	}
	var body struct {
		DisplayName     *string `json:"displayName"`
		Email           *string `json:"email"`
		CurrentPassword string  `json:"currentPassword"`
		NewPassword     string  `json:"newPassword"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body"))
		return
	}
	user, passwordChanged, err := s.auth.UpdateProfile(r.Context(), currentUser(r), localauth.UpdateProfileInput{
		DisplayName: body.DisplayName, Email: body.Email, CurrentPassword: body.CurrentPassword, NewPassword: body.NewPassword,
	})
	if err != nil {
		s.writeAuthError(w, err)
		return
	}
	if passwordChanged {
		http.SetCookie(w, sessionCookie(r, "", time.Unix(1, 0), -1))
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"user": user, "passwordChanged": passwordChanged})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.auth.ListUsers(r.Context(), currentUser(r))
	if err != nil {
		s.writeAuthError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, users)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string          `json:"username"`
		DisplayName string          `json:"displayName"`
		Email       string          `json:"email"`
		Role        domain.UserRole `json:"role"`
		Namespaces  []string        `json:"namespaces"`
		TenantID    string          `json:"tenantId"`
		Password    string          `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body"))
		return
	}
	if err := s.validateConfiguredNamespaces(body.Namespaces); err != nil {
		s.writeError(w, http.StatusBadRequest, err)
		return
	}
	user, err := s.auth.CreateUser(r.Context(), currentUser(r), localauth.CreateUserInput{
		Username: body.Username, DisplayName: body.DisplayName, Email: body.Email, Role: body.Role, Namespaces: body.Namespaces, Password: body.Password, TenantID: body.TenantID,
	})
	if err != nil {
		s.writeAuthError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, user)
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DisplayName *string          `json:"displayName"`
		Email       *string          `json:"email"`
		Role        *domain.UserRole `json:"role"`
		Namespaces  *[]string        `json:"namespaces"`
		TenantID    *string          `json:"tenantId"`
		Disabled    *bool            `json:"disabled"`
		Password    *string          `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeError(w, http.StatusBadRequest, fmt.Errorf("invalid JSON body"))
		return
	}
	if body.Namespaces != nil {
		if err := s.validateConfiguredNamespaces(*body.Namespaces); err != nil {
			s.writeError(w, http.StatusBadRequest, err)
			return
		}
	}
	user, err := s.auth.UpdateUser(r.Context(), currentUser(r), r.PathValue("id"), localauth.UpdateUserInput{
		DisplayName: body.DisplayName, Email: body.Email, Role: body.Role, Namespaces: body.Namespaces, Disabled: body.Disabled, Password: body.Password, TenantID: body.TenantID,
	})
	if err != nil {
		s.writeAuthError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, user)
}

func (s *Server) validateConfiguredNamespaces(namespaces []string) error {
	for _, namespace := range namespaces {
		if !s.config.NamespaceAllowed(namespace) {
			return fmt.Errorf("namespace %q is not configured for this service", namespace)
		}
	}
	return nil
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	if err := s.auth.DeleteUser(r.Context(), currentUser(r), r.PathValue("id")); err != nil {
		s.writeAuthError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) historyRange(r *http.Request) (time.Time, time.Time, error) {
	to := time.Now().UTC()
	days := s.config.HistoryDefaultDays
	if days <= 0 {
		days = 7
	}
	from := to.Add(-time.Duration(days) * 24 * time.Hour)
	var err error
	if value := strings.TrimSpace(r.URL.Query().Get("from")); value != "" {
		from, err = time.Parse(time.RFC3339, value)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid from timestamp; expected RFC3339")
		}
	}
	if value := strings.TrimSpace(r.URL.Query().Get("to")); value != "" {
		to, err = time.Parse(time.RFC3339, value)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid to timestamp; expected RFC3339")
		}
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, fmt.Errorf("from timestamp must be before to timestamp")
	}
	return from.UTC(), to.UTC(), nil
}

func (s *Server) metricRange(r *http.Request) (time.Time, time.Time, error) {
	to := time.Now().UTC()
	lookback := s.config.MetricsLookback
	if lookback <= 0 {
		lookback = time.Hour
	}
	from := to.Add(-lookback)
	var err error
	if value := strings.TrimSpace(r.URL.Query().Get("from")); value != "" {
		from, err = time.Parse(time.RFC3339, value)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid from timestamp; expected RFC3339")
		}
	}
	if value := strings.TrimSpace(r.URL.Query().Get("to")); value != "" {
		to, err = time.Parse(time.RFC3339, value)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid to timestamp; expected RFC3339")
		}
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, fmt.Errorf("from timestamp must be before to timestamp")
	}
	return from.UTC(), to.UTC(), nil
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requireAdmin(w, principal) {
		return
	}
	if index, ok := s.service.(interface {
		QueryAudit(context.Context, domain.User, domain.PageFilter) (domain.Page[domain.OperationAudit], error)
	}); ok {
		f, err := parsePage(r)
		if err != nil {
			s.writeError(w, 400, err)
			return
		}
		paged := r.URL.Query().Has("page") || r.URL.Query().Has("pageSize")
		if !paged {
			f.Size = 1000
		}
		result, err := index.QueryAudit(r.Context(), principal, f)
		if err != nil {
			s.writeServiceError(w, err)
			return
		}
		if !paged {
			s.writeJSON(w, 200, result.Items)
		} else {
			s.writeJSON(w, 200, result)
		}
		return
	}
	audits, err := s.service.ListAudit(r.Context())
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	filtered := make([]domain.OperationAudit, 0, len(audits))
	for _, audit := range audits {
		// Legacy Kubernetes SUBMIT/KILL audits have no tenant column populated.
		// Resolve their resource binding as well so they cannot leak workflow jobs.
		if s.flows != nil && audit.Namespace != "" && audit.ApplicationName != "" {
			allowed, err := s.flows.ApplicationTenant(r.Context(), principal, audit.Namespace, audit.ApplicationName)
			if err != nil {
				s.writeServiceError(w, err)
				return
			}
			if !allowed {
				continue
			}
		}
		tenantID := principal.TenantID
		if tenantID == "" {
			tenantID = "default"
		}
		if (audit.TenantID == "" || audit.TenantID == tenantID) && (audit.Namespace == "" || userCanAccessNamespace(principal, audit.Namespace)) {
			filtered = append(filtered, audit)
		}
	}
	s.writeJSON(w, http.StatusOK, filtered)
}

func (s *Server) management(w http.ResponseWriter) ManagementService {
	value, ok := s.service.(ManagementService)
	if !ok {
		s.writeError(w, http.StatusServiceUnavailable, fmt.Errorf("management features are unavailable"))
		return nil
	}
	return value
}

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
	value := s.management(w)
	if value == nil {
		return
	}
	items, err := value.ListTemplates(r.Context(), currentUser(r).Namespaces, currentUser(r).Can("templatesWrite") && r.URL.Query().Get("includeDisabled") == "true")
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, items)
}
func (s *Server) getTemplate(w http.ResponseWriter, r *http.Request) {
	value := s.management(w)
	if value == nil {
		return
	}
	item, err := value.GetTemplate(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	if !s.requireNamespace(w, currentUser(r), item.Namespace) {
		return
	}
	s.writeJSON(w, http.StatusOK, item)
}
func (s *Server) saveTemplate(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "templatesWrite") {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	var item domain.ApplicationTemplate
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
		s.writeError(w, 400, fmt.Errorf("invalid JSON body"))
		return
	}
	if id := r.PathValue("id"); id != "" {
		item.ID = id
		existing, err := value.GetTemplate(r.Context(), id)
		if err != nil {
			s.writeServiceError(w, err)
			return
		}
		if !s.requireNamespace(w, principal, existing.Namespace) {
			return
		}
	}
	if !s.requireNamespace(w, principal, item.Namespace) {
		return
	}
	saved, err := value.SaveTemplate(r.Context(), item, principal.Username)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	s.writeJSON(w, status, saved)
}
func (s *Server) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "templatesWrite") {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	item, err := value.GetTemplate(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	if !s.requireNamespace(w, principal, item.Namespace) {
		return
	}
	if err := value.DeleteTemplate(r.Context(), item.ID); err != nil {
		s.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *Server) copyTemplate(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "templatesWrite") {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	item, err := value.GetTemplate(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	if !s.requireNamespace(w, principal, item.Namespace) {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body)
	copied, err := value.CopyTemplate(r.Context(), item.ID, body.Name, principal.Username)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusCreated, copied)
}
func (s *Server) renderTemplate(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "templatesWrite") || !s.requirePermission(w, principal, "submit") {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	item, err := value.GetTemplate(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	if !s.requireNamespace(w, principal, item.Namespace) {
		return
	}
	var body struct {
		Values map[string]string `json:"values"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		s.writeError(w, 400, fmt.Errorf("invalid JSON body"))
		return
	}
	preview, err := value.RenderTemplate(r.Context(), item.ID, body.Values)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, preview)
}

func (s *Server) listFavorites(w http.ResponseWriter, r *http.Request) {
	value := s.management(w)
	if value == nil {
		return
	}
	items, err := value.ListFavorites(r.Context(), currentUser(r).ID)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, items)
}
func (s *Server) setFavorite(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requireNamespace(w, principal, r.PathValue("namespace")) {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	var body struct {
		Favorite bool `json:"favorite"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		s.writeError(w, 400, fmt.Errorf("invalid JSON body"))
		return
	}
	if err := value.SetFavorite(r.Context(), principal.ID, r.PathValue("namespace"), r.PathValue("name"), body.Favorite); err != nil {
		s.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type batchRequest struct {
	Operation string                   `json:"operation"`
	Reason    string                   `json:"reason"`
	Items     []domain.BatchActionItem `json:"items"`
}

func (s *Server) decodeBatch(w http.ResponseWriter, r *http.Request, principal domain.User) (batchRequest, bool) {
	var body batchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		s.writeError(w, 400, fmt.Errorf("invalid JSON body"))
		return body, false
	}
	body.Operation = strings.ToLower(body.Operation)
	if body.Operation != "kill" && body.Operation != "delete" {
		s.writeError(w, 400, fmt.Errorf("operation must be kill or delete"))
		return body, false
	}
	if !s.config.Feature(body.Operation) {
		s.writeError(w, 403, fmt.Errorf("operation disabled"))
		return body, false
	}
	if !s.requirePermission(w, principal, body.Operation) {
		return body, false
	}
	if len(body.Items) == 0 || len(body.Items) > 50 {
		s.writeError(w, 400, fmt.Errorf("batch must contain between 1 and 50 applications"))
		return body, false
	}
	seen := map[string]bool{}
	for _, item := range body.Items {
		key := item.Namespace + "/" + item.Name
		if item.Name == "" || item.UID == "" || seen[key] {
			s.writeError(w, 400, fmt.Errorf("each batch item requires a distinct application name and uid"))
			return body, false
		}
		seen[key] = true
		if !s.requireNamespace(w, principal, item.Namespace) {
			return body, false
		}
		if s.flows != nil {
			allowed, err := s.flows.ApplicationTenant(r.Context(), principal, item.Namespace, item.Name)
			if err != nil {
				s.writeServiceError(w, err)
				return body, false
			}
			if !allowed {
				s.writeError(w, 404, fmt.Errorf("resource not found in this tenant"))
				return body, false
			}
		}
	}
	return body, true
}
func (s *Server) batchPreview(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	body, ok := s.decodeBatch(w, r, principal)
	if !ok {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	items, err := value.BatchPreview(r.Context(), body.Operation, body.Items)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, items)
}
func (s *Server) batchExecute(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	body, ok := s.decodeBatch(w, r, principal)
	if !ok {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	result, err := value.BatchExecute(r.Context(), body.Operation, principal.Username, strings.TrimSpace(body.Reason), body.Items)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, result)
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	value := s.management(w)
	if value == nil {
		return
	}
	items, err := value.ListAlerts(r.Context(), currentUser(r).Namespaces)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, items)
}
func (s *Server) updateAlert(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "alertsWrite") {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	var body struct {
		Status        string `json:"status"`
		SilencedUntil string `json:"silencedUntil"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		s.writeError(w, 400, fmt.Errorf("invalid JSON body"))
		return
	}
	var until *time.Time
	if body.SilencedUntil != "" {
		parsed, err := time.Parse(time.RFC3339, body.SilencedUntil)
		if err != nil {
			s.writeError(w, 400, fmt.Errorf("invalid silencedUntil"))
			return
		}
		until = &parsed
	}
	if err := value.UpdateAlertStatus(r.Context(), r.PathValue("id"), body.Status, principal.Username, until, principal.Namespaces); err != nil {
		s.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request) {
	value := s.management(w)
	if value == nil {
		return
	}
	items, err := value.ListAlertRules(r.Context(), currentUser(r).Namespaces)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, items)
}
func (s *Server) saveAlertRule(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "alertsWrite") {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	var rule domain.AlertRule
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&rule); err != nil {
		s.writeError(w, 400, fmt.Errorf("invalid JSON body"))
		return
	}
	if id := r.PathValue("id"); id != "" {
		rule.ID = id
		visible, err := value.ListAlertRules(r.Context(), principal.Namespaces)
		if err != nil {
			s.writeServiceError(w, err)
			return
		}
		found := false
		for _, candidate := range visible {
			if candidate.ID == id {
				found = true
				break
			}
		}
		if !found {
			s.writeError(w, http.StatusNotFound, fmt.Errorf("alert rule not found"))
			return
		}
	}
	if len(rule.Namespaces) == 0 && len(principal.Namespaces) > 0 {
		rule.Namespaces = append([]string(nil), principal.Namespaces...)
	}
	for _, ns := range rule.Namespaces {
		if !s.requireNamespace(w, principal, ns) {
			return
		}
	}
	saved, err := value.SaveAlertRule(r.Context(), rule, principal.Username)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, saved)
}
func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request) {
	principal := currentUser(r)
	if !s.requirePermission(w, principal, "alertsWrite") {
		return
	}
	value := s.management(w)
	if value == nil {
		return
	}
	visible, err := value.ListAlertRules(r.Context(), principal.Namespaces)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	found := false
	for _, candidate := range visible {
		if candidate.ID == r.PathValue("id") {
			found = true
			break
		}
	}
	if !found {
		s.writeError(w, http.StatusNotFound, fmt.Errorf("alert rule not found"))
		return
	}
	if err := value.DeleteAlertRule(r.Context(), r.PathValue("id")); err != nil {
		s.writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
func (s *Server) listFingerprints(w http.ResponseWriter, r *http.Request) {
	value := s.management(w)
	if value == nil {
		return
	}
	items, err := value.ListFailureFingerprints(r.Context(), currentUser(r).Namespaces)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, http.StatusOK, items)
}

type principalContextKey struct{}

func (s *Server) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			if origin == "" {
				if referer := r.Header.Get("Referer"); referer != "" {
					if u, e := url.Parse(referer); e == nil {
						origin = u.Scheme + "://" + u.Host
					}
				}
			}
			if origin != "" {
				parsed, err := url.Parse(origin)
				host := r.Host
				if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
					host = strings.TrimSpace(strings.Split(forwarded, ",")[0])
				}
				if err != nil || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || !strings.EqualFold(parsed.Host, host) || !strings.EqualFold(parsed.Scheme, requestScheme(r)) {
					s.writeError(w, http.StatusForbidden, fmt.Errorf("cross-origin state-changing request rejected"))
					return
				}
			} else {
				mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if (r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin") || (mediaType != "application/json" && r.Header.Get("X-Requested-With") != "SparkControlCenter") {
					s.writeError(w, 403, fmt.Errorf("state-changing requests require a same-origin Origin/Referer or an explicit API request header"))
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions && strings.Contains(r.URL.Path, "/spark-ui/") {
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/v1/") || r.URL.Path == "/v1/auth/login" || r.URL.Path == "/v1/auth/logout" || r.URL.Path == "/v1/auth/oidc/login" || r.URL.Path == "/v1/auth/oidc/callback" {
			next.ServeHTTP(w, r)
			return
		}
		var user domain.User
		var err error
		ticket, ns, name, _ := sparkUITicketPath(r.URL.Path)
		if ticket != "" && r.Method == http.MethodGet {
			user, err = s.auth.AuthenticateSparkUITicket(r.Context(), ticket, ns, name)
		} else {
			cookie, cookieErr := r.Cookie("spark-console-session")
			if cookieErr != nil {
				s.writeAuthError(w, localauth.ErrUnauthorized)
				return
			}
			user, _, err = s.auth.Authenticate(r.Context(), cookie.Value)
		}
		if err != nil {
			if ticket == "" {
				http.SetCookie(w, sessionCookie(r, "", time.Unix(1, 0), -1))
			}
			s.writeAuthError(w, err)
			return
		}
		if s.flows != nil && strings.HasPrefix(r.URL.Path, "/v1/namespaces/") {
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) >= 5 && parts[3] == "applications" && parts[4] != "dry-run" {
				allowed, err := s.flows.ApplicationTenant(r.Context(), user, parts[2], parts[4])
				if err != nil {
					s.writeServiceError(w, err)
					return
				}
				if !allowed {
					s.writeError(w, 404, fmt.Errorf("resource not found in this tenant"))
					return
				}
			}
		}
		if capability := requestCapability(r); capability != "" && !s.requirePermission(w, user, capability) {
			return
		}
		ctx := domain.WithTenant(r.Context(), user.TenantID)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, principalContextKey{}, user)))
	})
}

func currentUser(r *http.Request) domain.User {
	user, _ := r.Context().Value(principalContextKey{}).(domain.User)
	return user
}

func (s *Server) requireAdmin(w http.ResponseWriter, user domain.User) bool {
	if user.Role != domain.RoleAdmin {
		s.writeAuthError(w, localauth.ErrForbidden)
		return false
	}
	return true
}

func (s *Server) requireNamespace(w http.ResponseWriter, user domain.User, namespace string) bool {
	if !s.config.NamespaceAllowed(namespace) || !userCanAccessNamespace(user, namespace) {
		s.writeAuthError(w, localauth.ErrNamespaceForbidden)
		return false
	}
	return true
}

func userCanAccessNamespace(user domain.User, namespace string) bool {
	if len(user.Namespaces) == 0 {
		return true
	}
	for _, allowed := range user.Namespaces {
		if allowed == namespace {
			return true
		}
	}
	return false
}

func sessionCookie(r *http.Request, value string, expires time.Time, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: "spark-console-session", Value: value, Path: "/", HttpOnly: true,
		Secure: requestScheme(r) == "https", SameSite: http.SameSiteLaxMode, Expires: expires, MaxAge: maxAge,
	}
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		// Forwarded headers are client-controlled unless verified by deployment
		// infrastructure. Use the configured public origin, never these headers.
		r.Header.Del("X-Forwarded-Host")
		r.Header.Del("X-Forwarded-Proto")
		r.Header.Del("X-Forwarded-Prefix")
		public := s.config.PublicURL
		if public == "" && s.config.OIDCRedirectURL != "" {
			if u, err := url.Parse(s.config.OIDCRedirectURL); err == nil {
				public = u.Scheme + "://" + u.Host
			}
		}
		if u, err := url.Parse(public); public != "" && err == nil {
			r.Header.Set("X-Forwarded-Host", u.Host)
			r.Header.Set("X-Forwarded-Proto", u.Scheme)
		}
		s.requests.Add(1)
		s.inFlight.Add(1)
		defer func() { s.inFlight.Add(-1); s.elapsedMicros.Add(uint64(time.Since(started).Microseconds())) }()
		wrapped := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		wrapped.Header().Set("X-Content-Type-Options", "nosniff")
		wrapped.Header().Set("Cache-Control", "no-store")
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.Error("panic while serving request", "panic", recovered, "stack", string(debug.Stack()))
				if !wrapped.wroteHeader {
					s.writeError(wrapped, http.StatusInternalServerError, fmt.Errorf("internal server error"))
				}
			}
			if wrapped.status >= 500 {
				s.errors.Add(1)
			}
			s.logger.Info("http request", "method", r.Method, "path", redactSparkUITicket(r.URL.Path), "status", wrapped.status, "duration_ms", time.Since(started).Milliseconds())
		}()
		next.ServeHTTP(wrapped, r)
	})
}

func (s *Server) writeServiceError(w http.ResponseWriter, err error) {
	status := service.HTTPStatus(err)
	s.writeError(w, status, err)
}

func (s *Server) writeAuthError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, localauth.ErrInvalidCredentials), errors.Is(err, localauth.ErrUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, localauth.ErrForbidden), errors.Is(err, localauth.ErrNamespaceForbidden):
		status = http.StatusForbidden
	case errors.Is(err, localauth.ErrUserNotFound):
		status = http.StatusNotFound
	case errors.Is(err, localauth.ErrUsernameExists), errors.Is(err, localauth.ErrLastAdmin), errors.Is(err, localauth.ErrSelfDelete):
		status = http.StatusConflict
	case errors.Is(err, localauth.ErrInvalidInput):
		status = http.StatusBadRequest
	}
	if status == http.StatusInternalServerError {
		s.logger.Error("local authentication request failed", "error", err)
		s.writeError(w, status, fmt.Errorf("internal authentication error"))
		return
	}
	s.writeError(w, status, err)
}

func (s *Server) writeError(w http.ResponseWriter, status int, err error) {
	s.writeJSON(w, status, map[string]string{"message": err.Error()})
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

func (w *statusWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func matches(app domain.SparkApplication, keyword, state, owner, namespace string) bool {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	if keyword != "" && !strings.Contains(strings.ToLower(app.Name+" "+app.Owner), keyword) {
		return false
	}
	return (state == "" || app.State == state) && (owner == "" || app.Owner == owner) && (namespace == "" || app.Namespace == namespace)
}

func safeReturnURL(r *http.Request, value, fallback string) string {
	if value == "" {
		return fallback
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User != nil || strings.ContainsAny(parsedPath(parsed), "\\\r\n") {
		return fallback
	}
	if !parsed.IsAbs() {
		if parsed.Host == "" && parsed.User == nil && strings.HasPrefix(parsed.Path, "/") && !strings.HasPrefix(parsed.Path, "//") {
			return parsed.String()
		}
		return fallback
	}
	host := r.Host
	if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
		host = strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	if parsed.Host != host || parsed.Scheme != requestScheme(r) {
		return fallback
	}
	return parsed.String()
}

func parsedPath(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.Path
}

func requestScheme(r *http.Request) string {
	if value := r.Header.Get("X-Forwarded-Proto"); value != "" {
		return strings.TrimSpace(strings.Split(value, ",")[0])
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func parseLimit(r *http.Request, fallback int) int {
	value, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

func parsePositive(value string, fallback int) int {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}
