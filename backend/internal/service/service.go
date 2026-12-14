package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sigs.k8s.io/yaml"
	"spark-control-center/backend/internal/config"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
	metrics "spark-control-center/backend/internal/prometheus"
	"spark-control-center/backend/internal/store"
)

type Kubernetes interface {
	Ready(context.Context, string) error
	ListSparkApplications(context.Context, string) ([]kube.Object, error)
	GetSparkApplication(context.Context, string, string) (kube.Object, error)
	CreateSparkApplication(context.Context, string, kube.Object) (kube.Object, error)
	DryRunCreateSparkApplication(context.Context, string, kube.Object) (kube.Object, error)
	WatchSparkApplications(context.Context, string, func(domain.ApplicationChange)) error
	DisableSparkApplicationRestart(context.Context, string, string) error
	DeleteSparkApplication(context.Context, string, string) error
	ForceDeletePod(context.Context, string, string) error
	TerminatePodByDeadline(context.Context, string, string) error
	ListPods(context.Context, string) ([]kube.Pod, error)
	ListNodes(context.Context) ([]kube.Object, error)
	ListPoolRequests(context.Context) (*kube.PoolRequests, error)
	ListNodeUsage(context.Context) (map[string]domain.ResourceAmount, error)
	PodLog(context.Context, string, string, int) ([]string, error)
	ListEvents(context.Context, string) ([]domain.KubernetesEvent, error)
}

type Prometheus interface {
	Usage(context.Context, string, []string) (map[string]metrics.PodUsage, []domain.MetricPoint, error)
	UsageRange(context.Context, string, []string, time.Time, time.Time) (map[string]metrics.PodUsage, []domain.MetricPoint, error)
}

const consoleOwnerAnnotation = "spark-control-center.io/submitted-by"

type LogSource interface {
	QueryLogs(context.Context, string, string, time.Time, time.Time, string, int) ([]domain.LogEntry, error)
}

type Service struct {
	config        config.Config
	kubernetes    Kubernetes
	prometheus    Prometheus
	logs          LogSource
	audits        store.AuditStore
	logger        *slog.Logger
	subMu         sync.RWMutex
	subscribers   map[chan domain.ApplicationChange]map[string]bool
	cacheMu       sync.Mutex
	listCache     map[string]*applicationCache
	webhookClient *http.Client
	webhookOnce   sync.Once
	overviewNodes atomic.Pointer[overviewNodeSnapshot]
}

func New(cfg config.Config, kubernetes Kubernetes, prometheus Prometheus, audits store.AuditStore, logger *slog.Logger, logSources ...LogSource) *Service {
	service := &Service{config: cfg, kubernetes: kubernetes, prometheus: prometheus, audits: audits, logger: logger, subscribers: map[chan domain.ApplicationChange]map[string]bool{}, listCache: map[string]*applicationCache{}, webhookClient: newWebhookClient(cfg.AlertWebhookTimeout)}
	if len(logSources) > 0 {
		service.logs = logSources[0]
	}
	return service
}

func (s *Service) StartWatch(ctx context.Context) {
	go s.collectHistory(ctx)
	go s.reconcileStops(ctx)
	if s.config.OverviewPoolsEnabled {
		go s.collectOverviewNodes(ctx)
	}
	for _, namespace := range s.config.Namespaces {
		namespace := namespace
		go func() {
			backoff := time.Second
			for ctx.Err() == nil {
				err := s.kubernetes.WatchSparkApplications(ctx, namespace, s.publishChange)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					s.logger.Warn("Kubernetes SparkApplication watch disconnected", "namespace", namespace, "error", err, "retry_in", backoff)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				if backoff < 30*time.Second {
					backoff *= 2
				}
			}
		}()
	}
}

func (s *Service) StartAlertEvaluator(ctx context.Context) {
	s.startAlertWebhookWorkers(ctx)
	ticker := time.NewTicker(s.config.AlertEvaluationInterval)
	go func() {
		defer ticker.Stop()
		for {
			if err := s.EvaluateAlerts(ctx, nil); err != nil && ctx.Err() == nil {
				s.logger.Warn("alert evaluation failed", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) Subscribe(ctx context.Context, namespaces []string) <-chan domain.ApplicationChange {
	channel := make(chan domain.ApplicationChange, 32)
	allowed := map[string]bool{}
	for _, namespace := range allowedNamespaces(s.config.Namespaces, namespaces) {
		allowed[namespace] = true
	}
	s.subMu.Lock()
	s.subscribers[channel] = allowed
	s.subMu.Unlock()
	go func() {
		<-ctx.Done()
		s.subMu.Lock()
		delete(s.subscribers, channel)
		close(channel)
		s.subMu.Unlock()
	}()
	return channel
}

func (s *Service) publishChange(change domain.ApplicationChange) {
	s.cacheMu.Lock()
	if cached := s.listCache[change.Namespace]; cached != nil {
		cached.expires = time.Time{}
		cached.version++
	}
	s.cacheMu.Unlock()
	s.subMu.RLock()
	defer s.subMu.RUnlock()
	for channel, namespaces := range s.subscribers {
		if !namespaces[change.Namespace] {
			continue
		}
		select {
		case channel <- change:
		default:
			s.logger.Warn("dropping slow SparkApplication subscriber event", "namespace", change.Namespace, "application", change.Name)
		}
	}
}

func (s *Service) Ready(ctx context.Context) error {
	if err := s.kubernetes.Ready(ctx, s.config.Namespaces[0]); err != nil {
		return fmt.Errorf("Kubernetes: %w", err)
	}
	if err := s.audits.Ping(ctx); err != nil {
		return fmt.Errorf("PostgreSQL: %w", err)
	}
	return nil
}

func (s *Service) ListApplications(ctx context.Context) ([]domain.SparkApplication, error) {
	return s.ListApplicationsForNamespaces(ctx, nil)
}

func (s *Service) listApplicationsUncached(ctx context.Context, namespaces []string) ([]domain.SparkApplication, error) {
	return s.listApplicationsWithManifests(ctx, namespaces, false)
}

func (s *Service) listApplicationsWithManifests(ctx context.Context, namespaces []string, saveManifest bool) ([]domain.SparkApplication, error) {
	applications := make([]domain.SparkApplication, 0)
	for _, namespace := range allowedNamespaces(s.config.Namespaces, namespaces) {
		objects, err := s.kubernetes.ListSparkApplications(ctx, namespace)
		if err != nil {
			return nil, fmt.Errorf("list SparkApplications in %s: %w", namespace, err)
		}
		pods, err := s.kubernetes.ListPods(ctx, namespace)
		if err != nil {
			return nil, fmt.Errorf("list pods in %s: %w", namespace, err)
		}
		podNames := sparkPodNames(objects, pods)
		usage, _, metricsErr := s.prometheus.Usage(ctx, namespace, podNames)
		if metricsErr != nil {
			s.logger.Warn("Prometheus pod query failed; returning Kubernetes data without live usage", "namespace", namespace, "error", metricsErr)
			usage = map[string]metrics.PodUsage{}
		}
		for _, object := range objects {
			related := relatedPods(object, pods)
			app := s.mapApplication(object, related, usage)
			if saveManifest {
				raw, e := json.Marshal(object)
				if e != nil {
					return nil, e
				}
				app.YAML = string(raw)
			}
			app.Diagnostics = diagnoseApplication(app)
			app.Lifecycle = buildLifecycle(app)
			applications = append(applications, app)
		}
	}
	sort.Slice(applications, func(i, j int) bool { return applications[i].CreatedAt > applications[j].CreatedAt })
	return applications, nil
}

// GetWorkflowApplication reads only authoritative live state. Reconciliation
// must not resurrect deleted resources from UI snapshots or wait for metrics/logs.
func (s *Service) GetWorkflowApplication(ctx context.Context, namespace, name string) (domain.SparkApplication, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return domain.SparkApplication{}, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	object, err := s.kubernetes.GetSparkApplication(ctx, namespace, name)
	if err != nil {
		return domain.SparkApplication{}, err
	}
	raw, err := json.Marshal(object)
	if err != nil {
		return domain.SparkApplication{}, err
	}
	return domain.SparkApplication{Name: name, Namespace: namespace, State: normalizedState(kube.String(object, "status", "applicationState", "state")), YAML: string(raw)}, nil
}

func (s *Service) GetApplication(ctx context.Context, namespace, name string) (domain.SparkApplication, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return domain.SparkApplication{}, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err != nil {
		return domain.SparkApplication{}, err
	}
	if snapshot != nil {
		return *snapshot, nil
	}
	name = kube.String(object, "metadata", "name")
	pods, err := s.kubernetes.ListPods(ctx, namespace)
	if err != nil {
		return domain.SparkApplication{}, err
	}
	related := relatedPods(object, pods)
	podNames := applicationPodNames(object, related)
	usage, history, metricsErr := s.prometheus.Usage(ctx, namespace, podNames)
	if metricsErr != nil {
		s.logger.Warn("Prometheus application query failed", "namespace", namespace, "application", name, "error", metricsErr)
		usage = map[string]metrics.PodUsage{}
		history = []domain.MetricPoint{}
	}
	app := s.mapApplication(object, related, usage)
	app.Metrics = history

	allEvents, eventErr := s.kubernetes.ListEvents(ctx, namespace)
	if eventErr != nil {
		s.logger.Warn("Kubernetes events query failed", "namespace", namespace, "application", name, "error", eventErr)
	} else {
		app.Events = filterEvents(allEvents, object, related)
		for i := len(app.Events) - 1; i >= 0; i-- {
			if app.Events[i].Reason == "FailedScheduling" {
				app.PendingReason = app.Events[i].Message
				break
			}
		}
	}
	verifiedDriver := ""
	for _, p := range related {
		if p.Role == "driver" {
			verifiedDriver = p.Name
			if p.Name == app.DriverPod {
				break
			}
		}
	}
	logs, logErr := s.kubernetes.PodLog(ctx, namespace, verifiedDriver, 5000)
	if logErr != nil {
		s.logger.Warn("driver log query failed", "namespace", namespace, "application", name, "pod", app.DriverPod, "error", logErr)
	} else {
		app.Logs = logs
	}
	raw, _ := json.MarshalIndent(object, "", "  ")
	app.YAML = string(raw) + "\n"
	app.Diagnostics = diagnoseApplication(app)
	app.Lifecycle = buildLifecycle(app)
	if err := s.audits.UpsertApplications(ctx, []domain.SparkApplication{app}); err != nil {
		s.logger.Warn("could not persist detailed SparkApplication snapshot", "namespace", namespace, "application", name, "error", err)
	}
	return app, nil
}

func (s *Service) GetApplicationMetrics(ctx context.Context, namespace, name string, from, to time.Time) ([]domain.MetricPoint, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return nil, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	if !from.Before(to) {
		return nil, &kube.APIError{StatusCode: 400, Message: "from timestamp must be before to timestamp"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	if snapshot != nil {
		from, to = historicalRange(*snapshot, from, to)
		if !from.Before(to) {
			return []domain.MetricPoint{}, nil
		}
		names := []string{snapshot.DriverPod}
		for _, p := range snapshot.Executors {
			names = append(names, p.Name)
		}
		_, points, e := s.prometheus.UsageRange(ctx, namespace, names, from, to)
		return points, e
	}
	from, to = historicalRange(s.mapApplication(object, nil, nil), from, to)
	if !from.Before(to) {
		return []domain.MetricPoint{}, nil
	}
	pods, err := s.kubernetes.ListPods(ctx, namespace)
	if err != nil {
		return nil, err
	}
	related := relatedPods(object, pods)
	podNames := applicationPodNames(object, related)
	_, history, err := s.prometheus.UsageRange(ctx, namespace, podNames, from, to)
	if err != nil {
		return nil, fmt.Errorf("query Prometheus application history: %w", err)
	}
	return history, nil
}

func (s *Service) SparkUIProxyTarget(ctx context.Context, namespace, name string) (string, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return "", &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err != nil {
		return "", err
	}
	if snapshot != nil {
		return "", archivedWriteError()
	}
	if normalizedState(kube.String(object, "status", "applicationState", "state")) != "RUNNING" {
		return "", &kube.APIError{StatusCode: 409, Message: "Spark UI proxy is available only for RUNNING applications"}
	}
	serviceName := strings.TrimSpace(kube.String(object, "status", "driverInfo", "webUIServiceName"))
	if !validDNSLabel(serviceName) {
		return "", &kube.APIError{StatusCode: 404, Message: "Spark driver UI Service is not available"}
	}
	port := int(kube.Int64(object, "status", "driverInfo", "webUIPort"))
	if port <= 0 {
		port = 4040
	}
	if port > 65535 {
		return "", &kube.APIError{StatusCode: 502, Message: "Spark driver UI Service has an invalid port"}
	}
	validator, ok := s.kubernetes.(interface {
		ValidateSparkUIService(context.Context, string, string, int, kube.Object) error
	})
	if !ok {
		return "", &kube.APIError{StatusCode: 503, Message: "Spark UI Service ownership validation unavailable"}
	}
	if err := validator.ValidateSparkUIService(ctx, namespace, serviceName, port, object); err != nil {
		return "", err
	}
	return fmt.Sprintf("http://%s.%s.svc:%d", serviceName, namespace, port), nil
}

func (s *Service) GetExecutorLogs(ctx context.Context, namespace, name, pod string, from, to time.Time, direction string, limit int) ([]domain.LogEntry, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return nil, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	if s.logs == nil {
		return nil, &kube.APIError{StatusCode: 503, Message: "Loki is not configured"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err != nil {
		return nil, err
	}
	validExecutor := false
	if snapshot != nil {
		for _, p := range snapshot.Executors {
			if p.Name == pod {
				validExecutor = true
			}
		}
		from, to = historicalRange(*snapshot, from, to)
		if !validExecutor {
			return nil, &kube.APIError{StatusCode: 404, Message: "executor does not belong to this application instance"}
		}
		if !from.Before(to) {
			return []domain.LogEntry{}, nil
		}
		return s.logs.QueryLogs(ctx, namespace, pod, from, to, direction, limit)
	}
	if states, ok := kube.Map(object, "status", "executorState"); ok {
		_, validExecutor = states[pod]
	}
	if !validExecutor {
		pods, listErr := s.kubernetes.ListPods(ctx, namespace)
		if listErr != nil {
			return nil, listErr
		}
		for _, related := range relatedPods(object, pods) {
			if related.Name == pod && strings.EqualFold(related.Role, "executor") {
				validExecutor = true
				break
			}
		}
	}
	if !validExecutor {
		return nil, &kube.APIError{StatusCode: 404, Message: "executor does not belong to this SparkApplication"}
	}
	from, to = historicalRange(s.mapApplication(object, nil, nil), from, to)
	if !from.Before(to) {
		return []domain.LogEntry{}, nil
	}
	entries, err := s.logs.QueryLogs(ctx, namespace, pod, from, to, direction, limit)
	if err != nil {
		return nil, fmt.Errorf("query executor logs: %w", err)
	}
	return entries, nil
}

func (s *Service) Summary(ctx context.Context, from, to time.Time) (domain.DashboardSummary, error) {
	return s.SummaryForNamespaces(ctx, from, to, nil)
}

func (s *Service) SummaryForNamespaces(ctx context.Context, from, to time.Time, namespaces []string) (domain.DashboardSummary, error) {
	selectedNamespaces := allowedNamespaces(s.config.Namespaces, namespaces)
	apps, err := s.ListApplicationsForNamespaces(ctx, namespaces)
	if err != nil {
		return domain.DashboardSummary{}, err
	}
	summary := domain.DashboardSummary{Total: len(apps), ByState: map[string]int{}, Applications: apps}
	expectedMetricPods := 0
	observedMetricPods := 0
	for _, app := range apps {
		summary.ByState[app.State]++
		if app.State != "RUNNING" {
			if app.State == "PENDING" || app.State == "SUBMITTED" || app.State == "FAILING" {
				for _, executor := range app.Executors {
					if executor.Node == "" {
						summary.NodePools.Pending++
					}
				}
			}
			continue
		}
		addResources(&summary.Requested, app.Driver.Request)
		expectedMetricPods++
		if app.Driver.Current != nil {
			addResources(&summary.Used, *app.Driver.Current)
			observedMetricPods++
		}
		for _, executor := range app.Executors {
			if executor.State != "RUNNING" && executor.State != "PENDING" {
				continue
			}
			addResources(&summary.Requested, executor.Resources.Request)
			if executor.Resources.Current != nil {
				addResources(&summary.Used, *executor.Resources.Current)
				observedMetricPods++
			}
			if executor.State == "RUNNING" {
				expectedMetricPods++
			}
			if executor.Node == "" {
				summary.NodePools.Pending++
			} else if executor.NodePool == "autoscale" {
				summary.NodePools.Autoscale++
			} else {
				summary.NodePools.Baseline++
			}
		}
	}
	summary.MetricsAvailable = expectedMetricPods == 0 || observedMetricPods > 0
	if nodes := s.overviewNodes.Load(); nodes != nil {
		summary.Capacity = nodes.fixedCapacity
		summary.ResourcePools = nodes.summarize(apps)
	}
	history := domain.HistorySummary{From: from.UTC().Format(time.RFC3339), To: to.UTC().Format(time.RFC3339)}
	var historyErr error
	if len(namespaces) == 0 || len(selectedNamespaces) > 0 {
		history, historyErr = s.audits.HistorySummary(ctx, from, to, selectedNamespaces)
	}
	if historyErr != nil {
		s.logger.Warn("application history query failed; deriving history from current Kubernetes objects", "error", historyErr)
		history = currentHistorySummary(apps, from, to)
	}
	summary.History = history
	return summary, nil
}

func (s *Service) KillApplication(ctx context.Context, namespace, name, operator, reason string) (domain.OperationAudit, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return domain.OperationAudit{}, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err == nil && snapshot != nil {
		err = archivedWriteError()
	}
	if err != nil {
		audit := domain.NewAudit(newID(), namespace, name, operator, reason, "FAILED", "SparkApplication lookup failed: "+err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	name = kube.String(object, "metadata", "name")
	state := normalizedState(kube.String(object, "status", "applicationState", "state"))
	if state != "RUNNING" && state != "SUBMITTED" {
		err = &kube.APIError{StatusCode: 409, Message: "only RUNNING or SUBMITTED SparkApplications can be killed"}
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "KILL", reason, "FAILED", err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	pods, err := s.kubernetes.ListPods(ctx, namespace)
	if err != nil {
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "KILL", reason, "FAILED", "Kubernetes pod lookup failed: "+err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	related := relatedPods(object, pods)
	statusDriver := kube.String(object, "status", "driverInfo", "podName")
	driverPod := ""
	var driver kube.Pod
	for _, pod := range related {
		if pod.Role == "driver" {
			if driverPod == "" || pod.Name == statusDriver {
				driverPod = pod.Name
				driver = pod
			}
			if pod.Name == statusDriver {
				break
			}
		}
	}
	if driverPod == "" {
		err := &kube.APIError{StatusCode: 409, Message: "Driver Pod ownership could not be verified; no Pods were terminated"}
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "KILL", reason, "FAILED", err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	var stopErr error
	if writer, ok := s.kubernetes.(interface {
		RequestApplicationStop(context.Context, string, kube.Object) error
	}); ok {
		stopErr = writer.RequestApplicationStop(ctx, namespace, object)
	} else {
		stopErr = s.kubernetes.DisableSparkApplicationRestart(ctx, namespace, name)
	}
	if err := stopErr; err != nil {
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "KILL", reason, "FAILED", "Could not disable SparkApplication restart policy: "+err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	if err := s.stopPod(ctx, namespace, driver); err != nil && HTTPStatus(err) != 404 {
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "KILL", reason, "FAILED", "Driver deadline termination failed: "+err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	executorsDeleted := 0
	for _, pod := range related {
		if pod.Role != "executor" {
			continue
		}
		if err := s.stopPod(ctx, namespace, pod); err != nil && HTTPStatus(err) != 404 {
			audit := domain.NewOperationAudit(newID(), namespace, name, operator, "KILL", reason, "FAILED", "Executor cleanup failed for "+pod.Name+": "+err.Error())
			s.persistAudit(ctx, audit)
			return audit, err
		}
		executorsDeleted++
	}
	audit := domain.NewOperationAudit(newID(), namespace, name, operator, "KILL", reason, "SUCCESS", fmt.Sprintf("Stop requested; Driver deadline set; %d executor pods cleaned; SparkApplication retained; resubmitted Drivers will also be stopped", executorsDeleted))
	if err := s.persistAudit(ctx, audit); err != nil {
		return audit, fmt.Errorf("SparkApplication pods were terminated but audit persistence failed: %w", err)
	}
	return audit, nil
}

func (s *Service) DryRunApplication(ctx context.Context, namespace, manifest, operator string) (domain.ManifestPreview, error) {
	object, name, warnings, err := s.prepareManifest(namespace, manifest, operator)
	if err != nil {
		return domain.ManifestPreview{}, err
	}
	accepted, err := s.kubernetes.DryRunCreateSparkApplication(ctx, namespace, object)
	if err != nil {
		return domain.ManifestPreview{}, err
	}
	cleanObjectForSubmission(accepted, namespace, name, operator)
	serverYAML, err := yaml.Marshal(accepted)
	if err != nil {
		return domain.ManifestPreview{}, fmt.Errorf("encode dry-run response: %w", err)
	}
	return domain.ManifestPreview{Name: name, Namespace: namespace, OriginalYAML: manifest, ServerYAML: string(serverYAML), Warnings: warnings, DryRunAccepted: true}, nil
}

func (s *Service) PrepareApplication(ctx context.Context, namespace, name, mode string) (domain.ManifestPreview, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return domain.ManifestPreview{}, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	if mode != "clone" && mode != "retry" {
		return domain.ManifestPreview{}, &kube.APIError{StatusCode: 400, Message: "mode must be clone or retry"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err != nil {
		return domain.ManifestPreview{}, err
	}
	if snapshot != nil {
		if strings.TrimSpace(snapshot.YAML) == "" {
			return domain.ManifestPreview{}, &kube.APIError{StatusCode: 404, Message: "historical YAML is unavailable"}
		}
		if unmarshalErr := yaml.Unmarshal([]byte(snapshot.YAML), &object); unmarshalErr != nil {
			return domain.ManifestPreview{}, fmt.Errorf("decode historical SparkApplication snapshot: %w", unmarshalErr)
		}
	}
	name = kube.String(object, "metadata", "name")
	newName := derivedApplicationName(name, mode)
	cleanObjectForSubmission(object, namespace, newName, "")
	if metadata, ok := kube.Map(object, "metadata"); ok {
		if annotations, ok := metadata["annotations"].(map[string]any); ok {
			delete(annotations, consoleOwnerAnnotation)
		}
	}
	manifest, err := yaml.Marshal(object)
	if err != nil {
		return domain.ManifestPreview{}, fmt.Errorf("encode prepared SparkApplication: %w", err)
	}
	return domain.ManifestPreview{Name: newName, Namespace: namespace, ServerYAML: string(manifest), Warnings: []string{}, DryRunAccepted: false}, nil
}

func (s *Service) SubmitApplication(ctx context.Context, namespace, manifest, operator string) (domain.SparkApplication, error) {
	object, name, _, err := s.prepareManifest(namespace, manifest, operator)
	if err != nil {
		return domain.SparkApplication{}, err
	}
	created, err := s.kubernetes.CreateSparkApplication(ctx, namespace, object)
	if err != nil {
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "SUBMIT", "", "FAILED", "Kubernetes create failed: "+err.Error())
		s.persistAudit(ctx, audit)
		return domain.SparkApplication{}, err
	}
	application := s.mapApplication(created, nil, map[string]metrics.PodUsage{})
	if raw, e := json.Marshal(created); e == nil {
		application.YAML = string(raw)
	}
	application.Diagnostics = diagnoseApplication(application)
	application.Lifecycle = buildLifecycle(application)
	if err := s.audits.UpsertApplications(ctx, []domain.SparkApplication{application}); err != nil {
		s.logger.Warn("could not persist submitted SparkApplication history", "namespace", namespace, "application", name, "error", err)
	}
	audit := domain.NewOperationAudit(newID(), namespace, name, operator, "SUBMIT", "", "SUCCESS", "SparkApplication created by Kubernetes API")
	if err := s.persistAudit(ctx, audit); err != nil {
		return application, fmt.Errorf("SparkApplication was created but audit persistence failed: %w", err)
	}
	return application, nil
}

func (s *Service) prepareManifest(namespace, manifest, operator string) (kube.Object, string, []string, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return nil, "", nil, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	var object kube.Object
	if err := yaml.Unmarshal([]byte(manifest), &object); err != nil {
		return nil, "", nil, &kube.APIError{StatusCode: 400, Message: "invalid SparkApplication YAML: " + err.Error()}
	}
	if kube.String(object, "apiVersion") != s.config.SparkAPIVersion || kube.String(object, "kind") != "SparkApplication" {
		return nil, "", nil, &kube.APIError{StatusCode: 400, Message: "YAML must contain kind SparkApplication with apiVersion " + s.config.SparkAPIVersion}
	}
	metadata, ok := kube.Map(object, "metadata")
	if !ok {
		return nil, "", nil, &kube.APIError{StatusCode: 400, Message: "YAML metadata is required"}
	}
	name := strings.TrimSpace(fmt.Sprint(metadata["name"]))
	if name == "" || name == "<nil>" {
		return nil, "", nil, &kube.APIError{StatusCode: 400, Message: "YAML metadata.name is required"}
	}
	if !validDNSLabel(name) {
		return nil, "", nil, &kube.APIError{StatusCode: 400, Message: "YAML metadata.name must be a valid DNS label"}
	}
	manifestNamespace := strings.TrimSpace(fmt.Sprint(metadata["namespace"]))
	if manifestNamespace == "<nil>" {
		manifestNamespace = ""
	}
	if manifestNamespace != "" && manifestNamespace != namespace {
		return nil, "", nil, &kube.APIError{StatusCode: 400, Message: "YAML metadata.namespace must match the selected namespace"}
	}
	cleanObjectForSubmission(object, namespace, name, operator)
	warnings := make([]string, 0)
	if kube.String(object, "spec", "image") == "" {
		warnings = append(warnings, "spec.image is empty; ensure driver/executor images are configured")
	}
	if kube.String(object, "spec", "restartPolicy", "type") == "" {
		warnings = append(warnings, "spec.restartPolicy.type is not set")
	}
	return object, name, warnings, nil
}

func cleanObjectForSubmission(object kube.Object, namespace, name, operator string) {
	metadata, ok := kube.Map(object, "metadata")
	if !ok {
		metadata = map[string]any{}
		object["metadata"] = metadata
	}
	metadata["name"] = name
	metadata["namespace"] = namespace
	if operator != "" {
		annotations, ok := metadata["annotations"].(map[string]any)
		if !ok {
			annotations = map[string]any{}
			metadata["annotations"] = annotations
		}
		annotations[consoleOwnerAnnotation] = operator
	}
	for field := range metadata {
		if field != "name" && field != "namespace" && field != "labels" && field != "annotations" {
			delete(metadata, field)
		}
	}
	if annotations, ok := metadata["annotations"].(map[string]any); ok {
		delete(annotations, "kubectl.kubernetes.io/last-applied-configuration")
		if operator == "" {
			delete(annotations, consoleOwnerAnnotation)
		}
		if len(annotations) == 0 {
			delete(metadata, "annotations")
		}
	}
	delete(object, "status")
	if metadata, ok := kube.Map(object, "metadata"); ok {
		if annotations, ok := metadata["annotations"].(map[string]any); ok {
			delete(annotations, kube.StopAnnotation)
		}
	}
}

func (s *Service) DeleteApplication(ctx context.Context, namespace, name, operator, reason string) (domain.OperationAudit, error) {
	if !s.config.NamespaceAllowed(namespace) {
		return domain.OperationAudit{}, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err == nil && snapshot != nil {
		err = archivedWriteError()
	}
	if err != nil {
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "DELETE", reason, "FAILED", "SparkApplication lookup failed: "+err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	name = kube.String(object, "metadata", "name")
	state := normalizedState(kube.String(object, "status", "applicationState", "state"))
	if !terminalState(state) {
		err = &kube.APIError{StatusCode: 409, Message: "only terminal SparkApplications can be deleted"}
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "DELETE", reason, "FAILED", err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	terminalApplication := s.mapApplication(object, nil, map[string]metrics.PodUsage{})
	terminalApplication.Diagnostics = diagnoseApplication(terminalApplication)
	terminalApplication.Lifecycle = buildLifecycle(terminalApplication)
	if detailed, detailErr := s.GetApplication(ctx, namespace, name); detailErr == nil {
		terminalApplication = detailed
	}
	if err := s.audits.UpsertApplications(ctx, []domain.SparkApplication{terminalApplication}); err != nil {
		s.logger.Warn("could not persist terminal SparkApplication before deletion", "namespace", namespace, "application", name, "error", err)
	}
	var deleteErr error
	if writer, ok := s.kubernetes.(interface {
		DeleteApplicationInstance(context.Context, string, string, string) error
	}); ok {
		deleteErr = writer.DeleteApplicationInstance(ctx, namespace, name, kube.String(object, "metadata", "uid"))
	} else {
		deleteErr = s.kubernetes.DeleteSparkApplication(ctx, namespace, name)
	}
	if err := deleteErr; err != nil {
		audit := domain.NewOperationAudit(newID(), namespace, name, operator, "DELETE", reason, "FAILED", "Kubernetes delete failed: "+err.Error())
		s.persistAudit(ctx, audit)
		return audit, err
	}
	audit := domain.NewOperationAudit(newID(), namespace, name, operator, "DELETE", reason, "SUCCESS", "Terminal SparkApplication deletion accepted by Kubernetes API")
	if err := s.persistAudit(ctx, audit); err != nil {
		return audit, fmt.Errorf("SparkApplication was deleted but audit persistence failed: %w", err)
	}
	return audit, nil
}

func (s *Service) ListAudit(ctx context.Context) ([]domain.OperationAudit, error) {
	return s.audits.List(ctx, 1000)
}

func (s *Service) persistAudit(ctx context.Context, audit domain.OperationAudit) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = s.audits.Insert(ctx, audit); err == nil {
			return nil
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 100 * time.Millisecond):
			}
		}
	}
	s.logger.Error("could not persist operation audit", "audit_id", audit.ID, "error", err)
	return err
}

func (s *Service) mapApplication(object kube.Object, pods []kube.Pod, usage map[string]metrics.PodUsage) domain.SparkApplication {
	name := kube.String(object, "metadata", "name")
	namespace := kube.String(object, "metadata", "namespace")
	annotations := kube.StringMap(object, "metadata", "annotations")
	driverPodName := firstNonEmpty(kube.String(object, "status", "driverInfo", "podName"), name+"-driver")
	state := normalizedState(kube.String(object, "status", "applicationState", "state"))
	app := domain.SparkApplication{
		WorkflowTaskID: annotations["spark-control-center.io/task-instance"],
		ID:             firstNonEmpty(kube.String(object, "metadata", "uid"), namespace+"/"+name), Name: name, Namespace: namespace,
		Cluster: s.config.ClusterName, Owner: firstNonEmpty(annotations[consoleOwnerAnnotation], "unknown"), State: state,
		CreatedAt:  kube.String(object, "metadata", "creationTimestamp"),
		StartedAt:  firstNonEmpty(kube.String(object, "status", "lastSubmissionAttemptTime"), kube.String(object, "status", "applicationState", "stateTransitionTime")),
		FinishedAt: kube.String(object, "status", "terminationTime"), Image: firstNonEmpty(kube.String(object, "spec", "image"), kube.String(object, "spec", "driver", "image")),
		SparkVersion: kube.String(object, "spec", "sparkVersion"), SparkApplicationID: kube.String(object, "status", "sparkApplicationId"),
		SparkUIAvailable: state == "RUNNING" && validDNSLabel(kube.String(object, "status", "driverInfo", "webUIServiceName")),
		EventLogEnabled:  eventLogEnabled(object),
		SubmissionID:     firstNonEmpty(kube.String(object, "status", "submissionID"), kube.String(object, "status", "submissionId"), kube.String(object, "metadata", "uid")),
		DriverPod:        driverPodName, Metrics: []domain.MetricPoint{}, Events: []domain.KubernetesEvent{}, Logs: []string{}, YAML: "",
		ErrorMessage: firstNonEmpty(kube.String(object, "status", "applicationState", "errorMessage"), kube.String(object, "status", "errorMessage")),
	}
	driverFallback := resourceFromSpec(object, "driver")
	executorFallback := resourceFromSpec(object, "executor")
	app.Driver = domain.PodResource{Request: driverFallback}

	executorByName := map[string]domain.ExecutorPod{}
	if states, ok := kube.Map(object, "status", "executorState"); ok {
		for podName, rawState := range states {
			raw := strings.ToUpper(strings.TrimSpace(fmt.Sprint(rawState)))
			executorByName[podName] = domain.ExecutorPod{Name: podName, State: executorPresentationState(state, raw), RawState: raw, Resources: domain.PodResource{Request: executorFallback}}
		}
	}
	nodePools := s.overviewNodes.Load()
	for _, pod := range pods {
		nodePool := pod.NodePool
		if nodePools != nil {
			if elastic, matched := nodePools.elasticByNode[pod.Node]; matched {
				nodePool = "baseline"
				if elastic {
					nodePool = "autoscale"
				}
			}
		}
		resource := domain.PodResource{Request: pod.Request}
		if resource.Request.CPU == 0 && resource.Request.MemoryGiB == 0 {
			if strings.EqualFold(pod.Role, "driver") || pod.Name == driverPodName {
				resource.Request = driverFallback
			} else {
				resource.Request = executorFallback
			}
		}
		if podUsage, ok := usage[pod.Name]; ok {
			current, peak := podUsage.Current, podUsage.Peak
			resource.Current, resource.Peak = &current, &peak
		}
		if strings.EqualFold(pod.Role, "driver") || pod.Name == driverPodName {
			app.Driver = resource
			app.DriverPod = pod.Name
			app.DriverNode = pod.Node
			app.DriverPhase = pod.Phase
			app.DriverNodePool = nodePool
			continue
		}
		executorByName[pod.Name] = domain.ExecutorPod{
			Name: pod.Name, State: executorPresentationState(state, pod.Phase), RawState: pod.Phase, Resources: resource, Node: pod.Node,
			NodePool: nodePool, StartedAt: pod.StartedAt, Restarts: pod.Restarts,
		}
	}
	if len(executorByName) == 0 {
		instances := int(kube.Int64(object, "spec", "executor", "instances"))
		for index := 0; index < instances; index++ {
			placeholderState := "PENDING"
			if state == "COMPLETED" {
				placeholderState = "SUCCEEDED"
			} else if state == "FAILED" || state == "SUBMISSION_FAILED" || state == "KILLED" {
				placeholderState = "FAILED"
			}
			podName := fmt.Sprintf("%s-executor-%d", name, index+1)
			executorByName[podName] = domain.ExecutorPod{Name: podName, State: placeholderState, Resources: domain.PodResource{Request: executorFallback}}
		}
	}
	app.Executors = make([]domain.ExecutorPod, 0, len(executorByName))
	for _, executor := range executorByName {
		app.Executors = append(app.Executors, executor)
	}
	sort.Slice(app.Executors, func(i, j int) bool { return app.Executors[i].Name < app.Executors[j].Name })
	return app
}

func eventLogEnabled(object kube.Object) bool {
	sparkConf, ok := kube.Map(object, "spec", "sparkConf")
	if !ok {
		return false
	}
	enabled := strings.EqualFold(strings.TrimSpace(fmt.Sprint(sparkConf["spark.eventLog.enabled"])), "true")
	directory := strings.TrimSpace(fmt.Sprint(sparkConf["spark.eventLog.dir"]))
	return enabled && directory != "" && directory != "<nil>"
}

func validDNSLabel(value string) bool {
	if value == "" || len(value) > 63 || value[0] == '-' || value[len(value)-1] == '-' {
		return false
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '-' {
			return false
		}
	}
	return true
}

func derivedApplicationName(name, mode string) string {
	suffix := "-copy"
	if mode == "retry" {
		suffix = "-retry-" + time.Now().UTC().Format("0601021504")
	}
	base := strings.TrimRight(name, "-")
	if len(base)+len(suffix) > 63 {
		base = strings.TrimRight(base[:63-len(suffix)], "-")
	}
	return base + suffix
}

func allowedNamespaces(configured, requested []string) []string {
	if len(requested) == 0 {
		return append([]string(nil), configured...)
	}
	wanted := map[string]bool{}
	for _, namespace := range requested {
		wanted[namespace] = true
	}
	result := make([]string, 0, len(requested))
	for _, namespace := range configured {
		if wanted[namespace] {
			result = append(result, namespace)
		}
	}
	return result
}

func diagnoseApplication(app domain.SparkApplication) []domain.ApplicationDiagnostic {
	text := strings.ToLower(app.ErrorMessage + " " + app.PendingReason)
	for _, event := range app.Events {
		text += " " + strings.ToLower(event.Reason+" "+event.Message)
	}
	diagnostics := make([]domain.ApplicationDiagnostic, 0)
	seen := map[string]bool{}
	add := func(code, severity, summary, detail, recommendation string) {
		if seen[code] {
			return
		}
		seen[code] = true
		if strings.TrimSpace(detail) == "" {
			parts := []string{app.PendingReason}
			for _, event := range app.Events {
				if event.Type == "Warning" || strings.Contains(strings.ToLower(event.Reason), "fail") {
					parts = append(parts, event.Reason+": "+event.Message)
					if len(parts) >= 6 {
						break
					}
				}
			}
			detail = strings.Join(compactEvidence(parts), "\n")
		}
		diagnostics = append(diagnostics, domain.ApplicationDiagnostic{Code: code, Severity: severity, Summary: summary, Detail: detail, Recommendation: recommendation})
	}
	if strings.Contains(text, "imagepullbackoff") || strings.Contains(text, "errimagepull") || strings.Contains(text, "failed to pull image") {
		add("IMAGE_PULL", "error", "Container image cannot be pulled", app.ErrorMessage, "Verify the image name, registry reachability, and imagePullSecrets.")
	}
	if strings.Contains(text, "failedscheduling") || strings.Contains(text, "failed scheduling") || strings.Contains(text, "insufficient cpu") || strings.Contains(text, "insufficient memory") {
		add("SCHEDULING", "warning", "Pod cannot be scheduled", app.PendingReason, "Review node selectors, taints, quotas, and available CPU or memory.")
	}
	if strings.Contains(text, "failedmount") || strings.Contains(text, "mountvolume") || strings.Contains(text, "configmap") && strings.Contains(text, "not found") {
		add("VOLUME_MOUNT", "error", "A referenced volume or configuration is unavailable", app.ErrorMessage, "Verify PVC, ConfigMap, Secret, and CSI driver references in the selected namespace.")
	}
	if strings.Contains(text, "oomkilled") || strings.Contains(text, "out of memory") {
		add("OOM", "error", "A Spark container exceeded its memory limit", app.ErrorMessage, "Increase memoryOverhead or memory limits and inspect the workload partition size.")
	}
	if strings.Contains(text, "executorlostfailure") || strings.Contains(text, "executor lost") {
		add("EXECUTOR_LOST", "warning", "One or more executors were lost", app.ErrorMessage, "Inspect Executor logs and node events for eviction, network, or memory pressure.")
	}
	if strings.Contains(text, "forbidden") || strings.Contains(text, "permission denied") {
		add("RBAC", "error", "Kubernetes permission was denied", app.ErrorMessage, "Check the Spark driver ServiceAccount and namespace-scoped RBAC bindings.")
	}
	if len(diagnostics) == 0 && (app.State == "FAILED" || app.State == "SUBMISSION_FAILED" || app.State == "FAILING") {
		add("APPLICATION_FAILED", "error", "Spark application failed", app.ErrorMessage, "Inspect Driver logs, Kubernetes events, and Executor logs for the root cause.")
	}
	return diagnostics
}

func buildLifecycle(app domain.SparkApplication) []domain.LifecycleEvent {
	result := make([]domain.LifecycleEvent, 0, len(app.Events)+3)
	if app.CreatedAt != "" {
		result = append(result, domain.LifecycleEvent{Time: app.CreatedAt, Type: "created", Title: "SparkApplication created"})
	}
	if app.StartedAt != "" {
		result = append(result, domain.LifecycleEvent{Time: app.StartedAt, Type: "started", Title: "Submission started"})
	}
	for _, event := range app.Events {
		if event.Timestamp != "" {
			result = append(result, domain.LifecycleEvent{Time: event.Timestamp, Type: strings.ToLower(event.Type), Title: event.Reason, Detail: event.Message})
		}
	}
	if app.FinishedAt != "" {
		result = append(result, domain.LifecycleEvent{Time: app.FinishedAt, Type: "finished", Title: "Application finished", Detail: app.State})
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Time < result[j].Time })
	return result
}

func relatedPods(object kube.Object, pods []kube.Pod) []kube.Pod {
	name := kube.String(object, "metadata", "name")
	uid := kube.String(object, "metadata", "uid")
	selectors := map[string]bool{}
	for _, pod := range pods {
		matched, conflict := podApplicationIdentity(pod, name, uid)
		if pod.Role == "driver" && matched && !conflict && pod.Labels["spark-app-selector"] != "" {
			selectors[pod.Labels["spark-app-selector"]] = true
		}
	}
	result := make([]kube.Pod, 0)
	for _, pod := range pods {
		matched, conflict := podApplicationIdentity(pod, name, uid)
		selectorMatch := pod.Role == "executor" && selectors[pod.Labels["spark-app-selector"]]
		if !conflict && (matched || selectorMatch) {
			result = append(result, pod)
		}
	}
	return result
}

func podApplicationIdentity(pod kube.Pod, name, uid string) (matched, conflict bool) {
	// Spark's native spark-app-name is the Spark job name. Different
	// SparkApplications can run the same job with the same native name.
	if value := pod.Labels["sparkoperator.k8s.io/app-name"]; value != "" {
		if value != name {
			return false, true
		}
		matched = true
	}
	if pod.ApplicationUID != "" {
		if pod.ApplicationUID != uid {
			return false, true
		}
		matched = true
	}
	return matched || (pod.Role == "driver" && pod.Name == name+"-driver"), false
}

func applicationPodNames(object kube.Object, related []kube.Pod) []string {
	seen := map[string]bool{}
	if driver := kube.String(object, "status", "driverInfo", "podName"); driver != "" {
		seen[driver] = true
	}
	if states, ok := kube.Map(object, "status", "executorState"); ok {
		for podName := range states {
			if podName != "" {
				seen[podName] = true
			}
		}
	}
	for _, pod := range related {
		seen[pod.Name] = true
	}
	result := make([]string, 0, len(seen))
	for name := range seen {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func sparkPodNames(objects []kube.Object, pods []kube.Pod) []string {
	seen := map[string]bool{}
	for _, object := range objects {
		for _, pod := range relatedPods(object, pods) {
			seen[pod.Name] = true
		}
	}
	result := make([]string, 0, len(seen))
	for name := range seen {
		result = append(result, name)
	}
	return result
}

func filterEvents(events []domain.KubernetesEvent, object kube.Object, pods []kube.Pod) []domain.KubernetesEvent {
	// Driver/Executor Pods may already be absent; their recorded names still identify relevant events.
	names := []string{kube.String(object, "metadata", "name"), kube.String(object, "status", "driverInfo", "podName")}
	if states, ok := kube.Map(object, "status", "executorState"); ok {
		for podName := range states {
			names = append(names, podName)
		}
	}
	for _, pod := range pods {
		names = append(names, pod.Name)
	}
	filtered := make([]domain.KubernetesEvent, 0)
	for _, event := range events {
		for _, name := range names {
			if name != "" && (event.InvolvedObject == name || strings.Contains(event.Message, name)) {
				filtered = append(filtered, event)
				break
			}
		}
	}
	sort.Slice(filtered, func(i, j int) bool { return filtered[i].Timestamp > filtered[j].Timestamp })
	return filtered
}

func resourceFromSpec(object kube.Object, component string) domain.ResourceAmount {
	cpuText := kube.String(object, "spec", component, "cores")
	memoryText := kube.String(object, "spec", component, "memory")
	cpu, _ := strconv.ParseFloat(cpuText, 64)
	return domain.ResourceAmount{CPU: cpu, MemoryGiB: parseSparkMemory(memoryText)}
}

func parseSparkMemory(value string) float64 {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0
	}
	lower := strings.ToLower(trimmed)
	units := []struct {
		suffix string
		gib    float64
	}{{"t", 1024}, {"g", 1}, {"m", 1.0 / 1024}, {"k", 1.0 / (1024 * 1024)}}
	for _, unit := range units {
		if strings.HasSuffix(lower, unit.suffix) && !strings.HasSuffix(lower, "i"+unit.suffix) {
			number, _ := strconv.ParseFloat(strings.TrimSuffix(lower, unit.suffix), 64)
			return number * unit.gib
		}
	}
	return kube.ParseMemoryGiB(trimmed)
}

func normalizedState(state string) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "RUNNING":
		return "RUNNING"
	case "COMPLETED", "SUCCEEDING":
		return "COMPLETED"
	case "FAILED":
		return "FAILED"
	case "SUBMISSION_FAILED":
		return "SUBMISSION_FAILED"
	case "PENDING", "PENDING_RERUN":
		return "PENDING"
	case "SUBMITTED", "NEW":
		return "SUBMITTED"
	case "FAILING", "INVALIDATING":
		return "FAILING"
	case "INVALIDATED", "KILLED":
		return "KILLED"
	default:
		return "UNKNOWN"
	}
}

func executorState(state string) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "RUNNING":
		return "RUNNING"
	case "PENDING", "UNKNOWN":
		return "PENDING"
	case "COMPLETED", "SUCCEEDED":
		return "SUCCEEDED"
	default:
		return "FAILED"
	}
}

func executorPresentationState(applicationState, rawExecutorState string) string {
	state := executorState(rawExecutorState)
	// Spark Operator keeps the historical executorState map after application completion.
	// Executors commonly receive SIGTERM during dynamic-allocation scale-down or final cleanup,
	// which is recorded as FAILED even though the SparkApplication completed successfully.
	if applicationState == "COMPLETED" && state == "FAILED" {
		return "TERMINATED"
	}
	return state
}

func terminalState(state string) bool {
	return state == "COMPLETED" || state == "FAILED" || state == "SUBMISSION_FAILED" || state == "KILLED" || state == "DELETED"
}

func currentHistorySummary(applications []domain.SparkApplication, from, to time.Time) domain.HistorySummary {
	result := domain.HistorySummary{From: from.UTC().Format(time.RFC3339), To: to.UTC().Format(time.RFC3339)}
	for _, app := range applications {
		createdAt, createdErr := time.Parse(time.RFC3339, app.CreatedAt)
		if createdErr == nil && !createdAt.Before(from) && !createdAt.After(to) {
			result.Submitted++
		}
		if app.State != "FAILED" && app.State != "SUBMISSION_FAILED" {
			continue
		}
		failedAt, failedErr := time.Parse(time.RFC3339, app.FinishedAt)
		if failedErr == nil && !failedAt.Before(from) && !failedAt.After(to) {
			result.Failed++
		}
	}
	return result
}

func addResources(target *domain.ResourceAmount, value domain.ResourceAmount) {
	target.CPU += value.CPU
	target.MemoryGiB += value.MemoryGiB
}

func newID() string {
	data := make([]byte, 16)
	if _, err := rand.Read(data); err != nil {
		return fmt.Sprintf("op-%d", time.Now().UnixNano())
	}
	return "op-" + hex.EncodeToString(data)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func max(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func (s *Service) templateStore() (store.TemplateStore, error) {
	value, ok := s.audits.(store.TemplateStore)
	if !ok {
		return nil, fmt.Errorf("template storage is unavailable")
	}
	return value, nil
}

func (s *Service) alertStore() (store.AlertStore, error) {
	value, ok := s.audits.(store.AlertStore)
	if !ok {
		return nil, fmt.Errorf("alert storage is unavailable")
	}
	return value, nil
}

func (s *Service) ListTemplates(ctx context.Context, namespaces []string, includeDisabled bool) ([]domain.ApplicationTemplate, error) {
	value, err := s.templateStore()
	if err != nil {
		return nil, err
	}
	return value.ListTemplates(ctx, allowedNamespaces(s.config.Namespaces, namespaces), includeDisabled)
}

func (s *Service) GetTemplate(ctx context.Context, id string) (domain.ApplicationTemplate, error) {
	value, err := s.templateStore()
	if err != nil {
		return domain.ApplicationTemplate{}, err
	}
	return value.GetTemplate(ctx, id)
}

func validateTemplate(item domain.ApplicationTemplate) error {
	if strings.TrimSpace(item.Name) == "" || strings.TrimSpace(item.Manifest) == "" {
		return &kube.APIError{StatusCode: 400, Message: "template name and manifest are required"}
	}
	if strings.Contains(strings.ToLower(item.Manifest), "kind: secret") || regexp.MustCompile(`(?mi)^\s*(stringData|data):\s*$`).MatchString(item.Manifest) {
		return &kube.APIError{StatusCode: 400, Message: "templates cannot contain Kubernetes Secret data"}
	}
	seen := map[string]bool{}
	for _, p := range item.Parameters {
		if !regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`).MatchString(p.Name) || seen[p.Name] {
			return &kube.APIError{StatusCode: 400, Message: "template parameter names must be unique identifiers"}
		}
		seen[p.Name] = true
		if !containsString([]string{"string", "integer", "number", "boolean", ""}, p.Type) {
			return &kube.APIError{StatusCode: 400, Message: "unsupported parameter type: " + p.Name}
		}
		if p.Pattern != "" {
			if _, err := regexp.Compile(p.Pattern); err != nil {
				return &kube.APIError{StatusCode: 400, Message: "invalid parameter pattern: " + p.Name}
			}
		}
		if strings.Contains(strings.ToLower(p.Name), "secret") || strings.Contains(strings.ToLower(p.Name), "password") || strings.Contains(strings.ToLower(p.Name), "token") {
			return &kube.APIError{StatusCode: 400, Message: "secret values cannot be template parameters; reference an existing Kubernetes Secret instead"}
		}
	}
	return nil
}

func (s *Service) SaveTemplate(ctx context.Context, item domain.ApplicationTemplate, operator string) (domain.ApplicationTemplate, error) {
	if !s.config.NamespaceAllowed(item.Namespace) {
		return item, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	if err := validateTemplate(item); err != nil {
		return item, err
	}
	manifest, err := normalizeTemplateManifest(item.Manifest, item.Namespace)
	if err != nil {
		return item, &kube.APIError{StatusCode: 400, Message: err.Error()}
	}
	item.Manifest = manifest
	value, err := s.templateStore()
	if err != nil {
		return item, err
	}
	item.CreatedBy = operator
	if item.ID != "" {
		prior, err := value.GetTemplate(ctx, item.ID)
		if err != nil {
			return item, err
		}
		if prior.Namespace != item.Namespace {
			return item, &kube.APIError{StatusCode: 400, Message: "a versioned template cannot move between namespaces; copy it instead"}
		}
	}
	return value.SaveTemplate(ctx, item)
}

func (s *Service) CopyTemplate(ctx context.Context, id, name, operator string) (domain.ApplicationTemplate, error) {
	value, err := s.templateStore()
	if err != nil {
		return domain.ApplicationTemplate{}, err
	}
	item, err := value.GetTemplate(ctx, id)
	if err != nil {
		return item, err
	}
	originalName := item.Name
	item.ID = ""
	item.Name = strings.TrimSpace(name)
	if item.Name == "" {
		item.Name = originalName + " copy"
	}
	item.Disabled = false
	item.Versions = nil
	return s.SaveTemplate(ctx, item, operator)
}

func (s *Service) DeleteTemplate(ctx context.Context, id string) error {
	value, err := s.templateStore()
	if err != nil {
		return err
	}
	return value.DeleteTemplate(ctx, id)
}

func validateParameter(p domain.TemplateParameter, value string) error {
	if p.Required && value == "" {
		return fmt.Errorf("parameter %s is required", p.Name)
	}
	if value == "" {
		return nil
	}
	switch p.Type {
	case "integer":
		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("parameter %s must be an integer", p.Name)
		}
	case "number":
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return fmt.Errorf("parameter %s must be a number", p.Name)
		}
	case "boolean":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("parameter %s must be a boolean", p.Name)
		}
	case "string", "":
	default:
		return fmt.Errorf("parameter %s has unsupported type", p.Name)
	}
	if len(p.Enum) > 0 && !containsString(p.Enum, value) {
		return fmt.Errorf("parameter %s is not an allowed value", p.Name)
	}
	if p.Pattern != "" {
		matched, _ := regexp.MatchString(p.Pattern, value)
		if !matched {
			return fmt.Errorf("parameter %s does not match its pattern", p.Name)
		}
	}
	return nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (s *Service) RenderTemplate(ctx context.Context, id string, values map[string]string) (domain.ManifestPreview, error) {
	storeValue, err := s.templateStore()
	if err != nil {
		return domain.ManifestPreview{}, err
	}
	item, err := storeValue.GetTemplate(ctx, id)
	if err != nil {
		return domain.ManifestPreview{}, err
	}
	if item.Disabled {
		return domain.ManifestPreview{}, &kube.APIError{StatusCode: 409, Message: "template is disabled"}
	}
	manifest, err := normalizeTemplateManifest(item.Manifest, item.Namespace)
	if err != nil {
		return domain.ManifestPreview{}, &kube.APIError{StatusCode: 400, Message: err.Error()}
	}
	replacements := map[string]any{}
	for _, p := range item.Parameters {
		value := values[p.Name]
		if value == "" {
			value = p.Default
		}
		if err := validateParameter(p, value); err != nil {
			return domain.ManifestPreview{}, &kube.APIError{StatusCode: 400, Message: err.Error()}
		}
		var typed any = value
		if value != "" {
			switch p.Type {
			case "integer":
				typed, _ = strconv.Atoi(value)
			case "number":
				typed, _ = strconv.ParseFloat(value, 64)
			case "boolean":
				typed, _ = strconv.ParseBool(value)
			}
		}
		replacements["{{"+p.Name+"}}"] = typed
	}
	var object kube.Object
	if err := yaml.Unmarshal([]byte(manifest), &object); err != nil {
		return domain.ManifestPreview{}, err
	}
	encoded, err := yaml.Marshal(renderTemplateValue(map[string]any(object), replacements))
	if err != nil {
		return domain.ManifestPreview{}, err
	}
	manifest = string(encoded)
	if unresolved := regexp.MustCompile(`\{\{[A-Za-z][A-Za-z0-9_]*\}\}`).FindString(manifest); unresolved != "" {
		return domain.ManifestPreview{}, &kube.APIError{StatusCode: 400, Message: "unresolved template parameter: " + unresolved}
	}
	return domain.ManifestPreview{Namespace: item.Namespace, ServerYAML: manifest, OriginalYAML: item.Manifest}, nil
}

func (s *Service) SetFavorite(ctx context.Context, userID, namespace, application string, favorite bool) error {
	value, err := s.templateStore()
	if err != nil {
		return err
	}
	return value.SetFavorite(ctx, userID, namespace, application, favorite)
}
func (s *Service) ListFavorites(ctx context.Context, userID string) ([]domain.ApplicationFavorite, error) {
	value, err := s.templateStore()
	if err != nil {
		return nil, err
	}
	return value.ListFavorites(ctx, userID)
}

func (s *Service) BatchPreview(ctx context.Context, operation string, items []domain.BatchActionItem) ([]domain.BatchActionItem, error) {
	result := make([]domain.BatchActionItem, 0, len(items))
	for _, item := range items {
		app, err := s.GetApplication(ctx, item.Namespace, item.Name)
		if err != nil {
			item.Allowed = false
			item.Reason = err.Error()
		} else if app.Historical {
			item.Allowed = false
			item.Reason = "application instance is archived"
		} else if operation == "kill" && !containsString([]string{"RUNNING", "SUBMITTED"}, app.State) {
			item.Allowed = false
			item.Reason = "application is not running or submitted"
		} else if operation == "delete" && !terminalState(app.State) {
			item.Allowed = false
			item.Reason = "application is not terminal"
		} else {
			item.Allowed = true
		}
		result = append(result, item)
	}
	return result, nil
}

func (s *Service) BatchExecute(ctx context.Context, operation, operator, reason string, items []domain.BatchActionItem) (domain.BatchActionResult, error) {
	preview, err := s.BatchPreview(ctx, operation, items)
	if err != nil {
		return domain.BatchActionResult{}, err
	}
	result := domain.BatchActionResult{Operation: strings.ToUpper(operation), Items: []domain.OperationAudit{}}
	for _, item := range preview {
		if !item.Allowed {
			audit := domain.NewOperationAudit(newID(), item.Namespace, item.Name, operator, strings.ToUpper(operation), reason, "FAILED", item.Reason)
			_ = s.persistAudit(ctx, audit)
			result.Items = append(result.Items, audit)
			continue
		}
		var audit domain.OperationAudit
		if operation == "kill" {
			audit, err = s.KillApplication(ctx, item.Namespace, item.Name, operator, reason)
		} else {
			audit, err = s.DeleteApplication(ctx, item.Namespace, item.Name, operator, reason)
		}
		if err != nil {
			audit = domain.NewOperationAudit(newID(), item.Namespace, item.Name, operator, strings.ToUpper(operation), reason, "FAILED", err.Error())
			_ = s.persistAudit(ctx, audit)
		}
		result.Items = append(result.Items, audit)
	}
	return result, nil
}

func validRule(rule domain.AlertRule) error {
	if strings.TrimSpace(rule.Name) == "" {
		return fmt.Errorf("rule name is required")
	}
	if !containsString([]string{"failure", "pending", "resource", "retries", "diagnostic"}, rule.Type) {
		return fmt.Errorf("unsupported alert rule type")
	}
	for _, code := range rule.DiagnosticCodes {
		if !regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`).MatchString(code) {
			return fmt.Errorf("diagnostic codes must be uppercase identifiers")
		}
	}
	if !containsString([]string{"info", "warning", "error"}, rule.Severity) {
		return fmt.Errorf("unsupported severity")
	}
	return nil
}
func (s *Service) ListAlertRules(ctx context.Context, namespaces []string) ([]domain.AlertRule, error) {
	value, err := s.alertStore()
	if err != nil {
		return nil, err
	}
	return value.ListAlertRules(ctx, allowedNamespaces(s.config.Namespaces, namespaces))
}
func (s *Service) SaveAlertRule(ctx context.Context, rule domain.AlertRule, operator string) (domain.AlertRule, error) {
	if err := validRule(rule); err != nil {
		return rule, &kube.APIError{StatusCode: 400, Message: err.Error()}
	}
	for _, ns := range rule.Namespaces {
		if !s.config.NamespaceAllowed(ns) {
			return rule, &kube.APIError{StatusCode: 403, Message: "namespace is not configured: " + ns}
		}
	}
	rule.CreatedBy = operator
	value, err := s.alertStore()
	if err != nil {
		return rule, err
	}
	return value.SaveAlertRule(ctx, rule)
}
func (s *Service) DeleteAlertRule(ctx context.Context, id string) error {
	value, err := s.alertStore()
	if err != nil {
		return err
	}
	return value.DeleteAlertRule(ctx, id)
}

func alertFingerprint(rule domain.AlertRule, app domain.SparkApplication, code string) string {
	sum := sha256.Sum256([]byte(rule.ID + "\x00" + app.Namespace + "\x00" + app.Name + "\x00" + code))
	return hex.EncodeToString(sum[:12])
}
func ruleApplies(rule domain.AlertRule, app domain.SparkApplication) bool {
	return len(rule.Namespaces) == 0 || containsString(rule.Namespaces, app.Namespace)
}
func evaluateRule(rule domain.AlertRule, app domain.SparkApplication, now time.Time) (domain.Alert, bool) {
	alert := domain.Alert{RuleID: rule.ID, RuleName: rule.Name, Namespace: app.Namespace, ApplicationName: app.Name, Severity: rule.Severity, Status: "active", Confidence: "high"}
	code := ""
	switch rule.Type {
	case "diagnostic":
		return alert, false // Evaluated separately, once per matching diagnostic code.
	case "failure":
		if !containsString([]string{"FAILED", "SUBMISSION_FAILED", "FAILING"}, app.State) {
			return alert, false
		}
		code = "application-failure"
		alert.Summary = "SparkApplication is in a failed state"
		alert.Evidence = []string{"state=" + app.State, app.ErrorMessage}
		alert.Recommendation = "Review diagnostics, Kubernetes events, and Driver logs."
	case "pending":
		if !containsString([]string{"PENDING", "SUBMITTED"}, app.State) {
			return alert, false
		}
		minutes := rule.ThresholdMinutes
		if minutes <= 0 {
			minutes = 10
		}
		created, _ := time.Parse(time.RFC3339, app.CreatedAt)
		if now.Sub(created) < time.Duration(minutes)*time.Minute {
			return alert, false
		}
		code = "long-pending"
		alert.Summary = fmt.Sprintf("SparkApplication has been pending for more than %d minutes", minutes)
		alert.Evidence = []string{"state=" + app.State, app.PendingReason}
		alert.Recommendation = "Inspect scheduling, image pull, quota, and volume events."
	case "resource":
		threshold := rule.ThresholdValue
		if threshold <= 0 {
			threshold = .95
		}
		requested := app.Driver.Request
		used := domain.ResourceAmount{}
		if app.Driver.Current != nil {
			used = *app.Driver.Current
		}
		for _, x := range app.Executors {
			addResources(&requested, x.Resources.Request)
			if x.Resources.Current != nil {
				addResources(&used, *x.Resources.Current)
			}
		}
		cpuRatio, memoryRatio := 0.0, 0.0
		if requested.CPU > 0 {
			cpuRatio = used.CPU / requested.CPU
		}
		if requested.MemoryGiB > 0 {
			memoryRatio = used.MemoryGiB / requested.MemoryGiB
		}
		if max(cpuRatio, memoryRatio) < threshold {
			return alert, false
		}
		code = "resource-pressure"
		alert.Summary = "SparkApplication resource usage exceeded its configured threshold"
		alert.Evidence = []string{fmt.Sprintf("cpu ratio=%.2f", cpuRatio), fmt.Sprintf("memory ratio=%.2f", memoryRatio)}
		alert.Confidence = "medium"
		alert.Recommendation = "Inspect sustained usage before adjusting Driver or Executor requests."
	case "retries":
		minimum := rule.MinimumRetries
		if minimum <= 0 {
			minimum = 3
		}
		count := int64(0)
		for _, event := range app.Events {
			if strings.Contains(strings.ToLower(event.Reason), "fail") || strings.Contains(strings.ToLower(event.Reason), "backoff") {
				count += maxInt64(event.Count, 1)
			}
		}
		if int(count) < minimum {
			return alert, false
		}
		code = "repeated-retries"
		alert.Summary = "Repeated Kubernetes failures or retries detected"
		alert.Evidence = []string{fmt.Sprintf("failure event count=%d", count)}
		alert.Recommendation = "Review the aggregated events and fix the repeated root cause before retrying."
	default:
		return alert, false
	}
	alert.Fingerprint = alertFingerprint(rule, app, code)
	alert.ID = "alert-" + alert.Fingerprint
	alert.Evidence = compactEvidence(alert.Evidence)
	return alert, true
}

func evaluateRuleAlerts(rule domain.AlertRule, app domain.SparkApplication, now time.Time) []domain.Alert {
	if rule.Type != "diagnostic" {
		if alert, matched := evaluateRule(rule, app, now); matched {
			return []domain.Alert{alert}
		}
		return nil
	}
	diagnostics := app.Diagnostics
	if len(diagnostics) == 0 {
		diagnostics = diagnoseApplication(app)
	}
	seen := map[string]bool{}
	result := []domain.Alert{}
	for _, diagnostic := range diagnostics {
		if seen[diagnostic.Code] || (len(rule.DiagnosticCodes) > 0 && !containsString(rule.DiagnosticCodes, diagnostic.Code)) {
			continue
		}
		seen[diagnostic.Code] = true
		fingerprint := alertFingerprint(rule, app, diagnostic.Code)
		result = append(result, domain.Alert{ID: "alert-" + fingerprint, Fingerprint: fingerprint, RuleID: rule.ID, RuleName: rule.Name,
			Namespace: app.Namespace, ApplicationName: app.Name, Severity: rule.Severity, Status: "active", Confidence: "high",
			Summary: diagnostic.Summary, Evidence: compactEvidence([]string{"diagnostic=" + diagnostic.Code, diagnostic.Detail}), Recommendation: diagnostic.Recommendation})
	}
	return result
}
func compactEvidence(values []string) []string {
	result := []string{}
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			result = append(result, v)
		}
	}
	return result
}
func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (s *Service) EvaluateAlerts(ctx context.Context, namespaces []string) error {
	if coordinator, ok := s.audits.(interface {
		RunAlertEvaluation(context.Context, time.Duration, func(context.Context) error) error
	}); ok {
		return coordinator.RunAlertEvaluation(ctx, s.config.AlertEvaluationInterval, func(ctx context.Context) error { return s.evaluateAlerts(ctx, namespaces) })
	}
	return s.evaluateAlerts(ctx, namespaces)
}

func (s *Service) evaluateAlerts(ctx context.Context, namespaces []string) error {
	value, err := s.alertStore()
	if err != nil {
		return err
	}
	rules, err := value.ListAlertRules(ctx, allowedNamespaces(s.config.Namespaces, namespaces))
	if err != nil {
		return err
	}
	apps, err := s.ListApplicationsForNamespaces(ctx, namespaces)
	if err != nil {
		return err
	}
	active := []string{}
	now := time.Now().UTC()
	details := map[string]domain.SparkApplication{}
	failed := map[string]bool{}
	scopedApps := map[string][]domain.SparkApplication{}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		ruleContext := domain.WithTenant(ctx, rule.TenantID)
		visible, cached := scopedApps[rule.TenantID]
		if !cached {
			visible = apps
			if filter, ok := s.audits.(interface {
				FilterTenantApplications(context.Context, []domain.SparkApplication) ([]domain.SparkApplication, error)
			}); ok {
				visible, err = filter.FilterTenantApplications(ruleContext, apps)
				if err != nil {
					return err
				}
			}
			scopedApps[rule.TenantID] = visible
		}
		for _, app := range visible {
			if !ruleApplies(rule, app) {
				continue
			}
			if rule.Type == "diagnostic" {
				// List responses do not include Pod events; fetch them for event-only diagnoses such as FailedMount.
				key := app.Namespace + "/" + app.Name
				detail, cached := details[key]
				if !cached {
					var detailErr error
					detail, detailErr = s.GetApplication(ctx, app.Namespace, app.Name)
					if detailErr != nil {
						failed[key] = true
						s.logger.Warn("collect alert diagnostics", "application", key, "error", detailErr)
						continue
					}
					details[key] = detail
				}
				app = detail
			}
			for _, alert := range evaluateRuleAlerts(rule, app, now) {
				active = append(active, alert.ID)
				var upsertErr error
				if rule.NotifyWebhook && s.config.AlertWebhookURL != "" {
					outbox, ok := s.audits.(store.AlertOutboxStore)
					if !ok {
						return fmt.Errorf("durable alert webhook outbox is unavailable")
					}
					_, _, upsertErr = outbox.UpsertAlertWithWebhook(ruleContext, alert, s.config.AlertWebhookURL)
				} else {
					_, _, upsertErr = value.UpsertAlert(ruleContext, alert)
				}
				if upsertErr != nil {
					return upsertErr
				}
			}
		}
	}
	if len(failed) > 0 {
		previous, err := value.ListAlerts(ctx, nil)
		if err != nil {
			return err
		}
		for _, alert := range previous {
			if failed[alert.Namespace+"/"+alert.ApplicationName] {
				active = append(active, alert.ID)
			}
		}
	}
	return value.ResolveInactiveAlerts(ctx, active)
}
func (s *Service) ListAlerts(ctx context.Context, namespaces []string) ([]domain.Alert, error) {
	value, err := s.alertStore()
	if err != nil {
		return nil, err
	}
	return value.ListAlerts(ctx, allowedNamespaces(s.config.Namespaces, namespaces))
}
func (s *Service) UpdateAlertStatus(ctx context.Context, id, status, operator string, silencedUntil *time.Time, namespaces []string) error {
	if !containsString([]string{"acknowledged", "silenced", "active"}, status) {
		return &kube.APIError{StatusCode: 400, Message: "invalid alert status"}
	}
	value, err := s.alertStore()
	if err != nil {
		return err
	}
	return value.UpdateAlertStatus(ctx, id, status, operator, silencedUntil, allowedNamespaces(s.config.Namespaces, namespaces))
}
func (s *Service) ListFailureFingerprints(ctx context.Context, namespaces []string) ([]domain.FailureFingerprint, error) {
	value, err := s.alertStore()
	if err != nil {
		return nil, err
	}
	return value.ListFailureFingerprints(ctx, allowedNamespaces(s.config.Namespaces, namespaces))
}

func HTTPStatus(err error) int {
	var apiErr *kube.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode > 0 {
		return apiErr.StatusCode
	}
	if errors.Is(err, store.ErrTemplateNotFound) || errors.Is(err, store.ErrSnapshotNotFound) || errors.Is(err, store.ErrAlertNotFound) {
		return http.StatusNotFound
	}
	return 500
}
