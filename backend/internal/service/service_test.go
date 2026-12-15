package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
	"spark-control-center/backend/internal/config"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
	metrics "spark-control-center/backend/internal/prometheus"
	"spark-control-center/backend/internal/store"
)

type fakeKubernetes struct {
	object           kube.Object
	pods             []kube.Pod
	deleteErr        error
	podDeleteErr     error
	restartPatchErr  error
	deleted          bool
	restartDisabled  bool
	driverTerminated bool
	deletedPods      []string
	created          kube.Object
	createErr        error
	events           []domain.KubernetesEvent
}

func (f *fakeKubernetes) ValidateSparkUIService(context.Context, string, string, int, kube.Object) error {
	return nil
}

func (f *fakeKubernetes) Ready(context.Context, string) error { return nil }
func (f *fakeKubernetes) ListSparkApplications(context.Context, string) ([]kube.Object, error) {
	return []kube.Object{f.object}, nil
}
func (f *fakeKubernetes) GetSparkApplication(context.Context, string, string) (kube.Object, error) {
	return f.object, nil
}
func (f *fakeKubernetes) CreateSparkApplication(_ context.Context, _ string, object kube.Object) (kube.Object, error) {
	if f.createErr != nil {
		return nil, f.createErr
	}
	f.created = object
	if f.object != nil {
		return f.object, nil
	}
	return object, nil
}
func (f *fakeKubernetes) DryRunCreateSparkApplication(_ context.Context, _ string, object kube.Object) (kube.Object, error) {
	f.created = object
	return object, nil
}
func (f *fakeKubernetes) WatchSparkApplications(context.Context, string, func(domain.ApplicationChange)) error {
	return nil
}
func (f *fakeKubernetes) DisableSparkApplicationRestart(context.Context, string, string) error {
	f.restartDisabled = f.restartPatchErr == nil
	return f.restartPatchErr
}
func (f *fakeKubernetes) DeleteSparkApplication(context.Context, string, string) error {
	f.deleted = f.deleteErr == nil
	return f.deleteErr
}
func (f *fakeKubernetes) ForceDeletePod(_ context.Context, _, name string) error {
	if f.podDeleteErr != nil {
		return f.podDeleteErr
	}
	f.deletedPods = append(f.deletedPods, name)
	return nil
}
func (f *fakeKubernetes) TerminatePodByDeadline(_ context.Context, _, name string) error {
	if f.podDeleteErr != nil {
		return f.podDeleteErr
	}
	f.driverTerminated = true
	f.deletedPods = append(f.deletedPods, "deadline:"+name)
	return nil
}
func (f *fakeKubernetes) ListPods(context.Context, string) ([]kube.Pod, error) { return f.pods, nil }
func (f *fakeKubernetes) ListNodes(context.Context) ([]kube.Object, error)     { return nil, nil }
func (f *fakeKubernetes) ListPoolRequests(context.Context) (*kube.PoolRequests, error) {
	return nil, nil
}
func (f *fakeKubernetes) ListNodeUsage(context.Context) (map[string]domain.ResourceAmount, error) {
	return nil, nil
}
func (f *fakeKubernetes) PodLog(context.Context, string, string, int) ([]string, error) {
	return []string{"INFO ready"}, nil
}
func (f *fakeKubernetes) ListEvents(context.Context, string) ([]domain.KubernetesEvent, error) {
	return f.events, nil
}

type fakePrometheus struct{}

func (fakePrometheus) Usage(context.Context, string, []string) (map[string]metrics.PodUsage, []domain.MetricPoint, error) {
	return map[string]metrics.PodUsage{"demo-driver": {Current: domain.ResourceAmount{CPU: 0.5, MemoryGiB: 1}, Peak: domain.ResourceAmount{CPU: 0.8, MemoryGiB: 1.5}}}, []domain.MetricPoint{}, nil
}
func (fakePrometheus) UsageRange(context.Context, string, []string, time.Time, time.Time) (map[string]metrics.PodUsage, []domain.MetricPoint, error) {
	return map[string]metrics.PodUsage{}, []domain.MetricPoint{{Time: "2026-09-20T00:01:00Z", CPU: 0.5, MemoryGiB: 1}}, nil
}

type fakeLogSource struct {
	entries []domain.LogEntry
}

func (f fakeLogSource) QueryLogs(context.Context, string, string, time.Time, time.Time, string, int) ([]domain.LogEntry, error) {
	return f.entries, nil
}

type fakeStore struct{ rows []domain.OperationAudit }

type workflowKubernetes struct {
	fakeKubernetes
	getErr error
}

func (f *workflowKubernetes) GetSparkApplication(context.Context, string, string) (kube.Object, error) {
	return f.object, f.getErr
}
func (f *workflowKubernetes) ListPods(context.Context, string) ([]kube.Pod, error) {
	panic("workflow polling must not load UI details")
}

type workflowSnapshotStore struct {
	fakeStore
	lookups int
}

func (f *workflowSnapshotStore) GetApplicationSnapshot(context.Context, string, string) (domain.SparkApplication, error) {
	f.lookups++
	return domain.SparkApplication{State: "RUNNING"}, nil
}

func TestWorkflowPollingUsesLiveStateWithoutSnapshotFallback(t *testing.T) {
	kubernetes := &workflowKubernetes{fakeKubernetes: fakeKubernetes{object: runningObject()}}
	audits := &workflowSnapshotStore{}
	svc := New(config.Config{Namespaces: []string{"spark"}}, kubernetes, nil, audits, slog.New(slog.NewTextHandler(io.Discard, nil)))
	app, err := svc.GetWorkflowApplication(context.Background(), "spark", "demo")
	if err != nil || app.State != "RUNNING" || app.YAML == "" {
		t.Fatal(app, err)
	}
	kubernetes.getErr = &kube.APIError{StatusCode: 404, Message: "not found"}
	if _, err = svc.GetWorkflowApplication(context.Background(), "spark", "demo"); err == nil || audits.lookups != 0 {
		t.Fatalf("deleted resource revived from snapshot: %v lookups=%d", err, audits.lookups)
	}
}

func (f *fakeStore) Insert(_ context.Context, row domain.OperationAudit) error {
	f.rows = append(f.rows, row)
	return nil
}
func (f *fakeStore) List(context.Context, int) ([]domain.OperationAudit, error)          { return f.rows, nil }
func (f *fakeStore) UpsertApplications(context.Context, []domain.SparkApplication) error { return nil }
func (f *fakeStore) HistorySummary(_ context.Context, from, to time.Time, _ []string) (domain.HistorySummary, error) {
	return domain.HistorySummary{Submitted: 1, From: from.UTC().Format(time.RFC3339), To: to.UTC().Format(time.RFC3339)}, nil
}
func (f *fakeStore) GetApplicationSnapshot(context.Context, string, string) (domain.SparkApplication, error) {
	return domain.SparkApplication{}, store.ErrSnapshotNotFound
}
func (f *fakeStore) Ping(context.Context) error { return nil }
func (f *fakeStore) Close()                     {}

type fakeAlertStore struct {
	fakeStore
	rules   []domain.AlertRule
	upserts int
}

func (f *fakeAlertStore) ListAlertRules(context.Context, []string) ([]domain.AlertRule, error) {
	return f.rules, nil
}
func (f *fakeAlertStore) SaveAlertRule(_ context.Context, rule domain.AlertRule) (domain.AlertRule, error) {
	return rule, nil
}
func (f *fakeAlertStore) DeleteAlertRule(context.Context, string) error { return nil }
func (f *fakeAlertStore) UpsertAlert(_ context.Context, alert domain.Alert) (domain.Alert, bool, error) {
	f.upserts++
	alert.FirstSeenAt = "2026-09-28T06:20:15.123Z"
	alert.LastSeenAt = time.Date(2026, 9, 28, 6, 20, 14+f.upserts, 123000000, time.UTC).Format(time.RFC3339Nano)
	return alert, f.upserts == 1, nil
}
func (f *fakeAlertStore) ResolveInactiveAlerts(context.Context, []string) error { return nil }
func (f *fakeAlertStore) ListAlerts(context.Context, []string) ([]domain.Alert, error) {
	return nil, nil
}
func (f *fakeAlertStore) UpdateAlertStatus(context.Context, string, string, string, *time.Time, []string) error {
	return nil
}
func (f *fakeAlertStore) ListFailureFingerprints(context.Context, []string) ([]domain.FailureFingerprint, error) {
	return nil, nil
}

func runningObject() kube.Object {
	return kube.Object{
		"apiVersion": "sparkoperator.k8s.io/v1beta2", "kind": "SparkApplication",
		"metadata": map[string]any{"name": "demo", "namespace": "spark", "uid": "uid-1", "creationTimestamp": "2026-09-20T00:00:00Z", "labels": map[string]any{"owner": "data-team"}},
		"spec":     map[string]any{"image": "spark:3.5", "sparkVersion": "3.5.3", "driver": map[string]any{"cores": float64(1), "memory": "2g"}, "executor": map[string]any{"cores": float64(2), "memory": "4g"}},
		"status":   map[string]any{"applicationState": map[string]any{"state": "RUNNING"}, "driverInfo": map[string]any{"podName": "demo-driver"}, "submissionID": "sub-1"},
	}
}

func completedObject() kube.Object {
	object := runningObject()
	status := object["status"].(map[string]any)
	status["applicationState"] = map[string]any{"state": "COMPLETED"}
	status["executorState"] = map[string]any{
		"demo-exec-1": "FAILED",
		"demo-exec-2": "COMPLETED",
	}
	status["terminationTime"] = "2026-09-20T00:05:00Z"
	return object
}

func TestListMapsRealResources(t *testing.T) {
	kubernetes := &fakeKubernetes{object: runningObject(), pods: []kube.Pod{{Name: "demo-driver", Namespace: "spark", Role: "driver", Phase: "RUNNING", Node: "worker-1", NodePool: "baseline", Request: domain.ResourceAmount{CPU: 1, MemoryGiB: 2}, Labels: map[string]string{"sparkoperator.k8s.io/app-name": "demo"}}}}
	store := &fakeStore{}
	svc := New(config.Config{ClusterName: "kubernetes", Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	apps, err := svc.ListApplications(context.Background())
	if err != nil || len(apps) != 1 {
		t.Fatalf("list failed: apps=%d err=%v", len(apps), err)
	}
	app := apps[0]
	if app.State != "RUNNING" || app.Owner != "unknown" || app.Driver.Current == nil || app.Driver.Current.CPU != 0.5 {
		t.Fatalf("unexpected mapped application: %#v", app)
	}
}

func TestKillRetainsApplicationAndForceDeletesPods(t *testing.T) {
	kubernetes := &fakeKubernetes{object: runningObject(), pods: []kube.Pod{
		{Name: "demo-driver", Role: "driver", Labels: map[string]string{"sparkoperator.k8s.io/app-name": "demo"}},
		{Name: "demo-exec-1", Role: "executor", Labels: map[string]string{"sparkoperator.k8s.io/app-name": "demo"}},
	}}
	store := &fakeStore{}
	svc := New(config.Config{Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	audit, err := svc.KillApplication(context.Background(), "spark", "demo", "alice", "test")
	if err != nil || kubernetes.deleted || !kubernetes.restartDisabled || !kubernetes.driverTerminated || audit.Result != "SUCCESS" || len(store.rows) != 1 {
		t.Fatalf("unexpected kill result: appDeleted=%v restartDisabled=%v driverTerminated=%v audit=%#v rows=%d err=%v", kubernetes.deleted, kubernetes.restartDisabled, kubernetes.driverTerminated, audit, len(store.rows), err)
	}
	if audit.Operation != "KILL" || audit.Operator != "alice" || len(kubernetes.deletedPods) != 2 || kubernetes.deletedPods[0] != "deadline:demo-driver" || kubernetes.deletedPods[1] != "demo-exec-1" {
		t.Fatalf("expected retained failed driver and deleted executor, pods=%v audit=%#v", kubernetes.deletedPods, audit)
	}
}

func TestKillSubmittedApplicationWithPendingDriver(t *testing.T) {
	object := runningObject()
	object["status"].(map[string]any)["applicationState"] = map[string]any{"state": "SUBMITTED"}
	kubernetes := &fakeKubernetes{object: object, pods: []kube.Pod{{Name: "demo-driver", Role: "driver", Phase: "PENDING", Labels: map[string]string{"sparkoperator.k8s.io/app-name": "demo"}}}}
	store := &fakeStore{}
	svc := New(config.Config{Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	audit, err := svc.KillApplication(context.Background(), "spark", "demo", "alice", "image pull backoff")
	if err != nil || audit.Result != "SUCCESS" || !kubernetes.restartDisabled || !kubernetes.driverTerminated {
		t.Fatalf("submitted application should be terminable: audit=%#v err=%v", audit, err)
	}
}

func TestKillFailureIsAudited(t *testing.T) {
	kubernetes := &fakeKubernetes{object: runningObject(), pods: []kube.Pod{{Name: "demo-driver", Role: "driver", ApplicationUID: "uid-1"}}, podDeleteErr: errors.New("forbidden")}
	store := &fakeStore{}
	svc := New(config.Config{Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	audit, err := svc.KillApplication(context.Background(), "spark", "demo", "alice", "test")
	if err == nil || audit.Result != "FAILED" || len(store.rows) != 1 {
		t.Fatalf("expected failed audit, got audit=%#v rows=%d err=%v", audit, len(store.rows), err)
	}
}

func TestSubmitCreatesApplicationAndAudits(t *testing.T) {
	created := runningObject()
	kubernetes := &fakeKubernetes{object: created}
	store := &fakeStore{}
	svc := New(config.Config{ClusterName: "kubernetes", Namespaces: []string{"spark"}, SparkAPIVersion: "sparkoperator.k8s.io/v1beta2"}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	manifest := "apiVersion: sparkoperator.k8s.io/v1beta2\nkind: SparkApplication\nmetadata:\n  name: demo\n  namespace: spark\nspec:\n  image: spark:3.5\n"
	app, err := svc.SubmitApplication(context.Background(), "spark", manifest, "alice")
	if err != nil || kubernetes.created == nil || app.Name != "demo" || len(store.rows) != 1 || store.rows[0].Operation != "SUBMIT" || store.rows[0].Operator != "alice" {
		t.Fatalf("unexpected submit: app=%#v created=%#v audit=%#v err=%v", app, kubernetes.created, store.rows, err)
	}
	annotations := kube.StringMap(kubernetes.created, "metadata", "annotations")
	if annotations[consoleOwnerAnnotation] != "alice" {
		t.Fatalf("expected console owner annotation, got %#v", annotations)
	}
}

func TestSubmitRejectsNamespaceMismatch(t *testing.T) {
	svc := New(config.Config{Namespaces: []string{"spark"}, SparkAPIVersion: "sparkoperator.k8s.io/v1beta2"}, &fakeKubernetes{}, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	manifest := "apiVersion: sparkoperator.k8s.io/v1beta2\nkind: SparkApplication\nmetadata:\n  name: demo\n  namespace: other\n"
	if _, err := svc.SubmitApplication(context.Background(), "spark", manifest, "alice"); err == nil {
		t.Fatal("expected namespace mismatch to be rejected")
	}
}

func TestDryRunSanitizesManifestAndReturnsServerPreview(t *testing.T) {
	kubernetes := &fakeKubernetes{}
	svc := New(config.Config{Namespaces: []string{"spark"}, SparkAPIVersion: "sparkoperator.k8s.io/v1beta2"}, kubernetes, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	manifest := "apiVersion: sparkoperator.k8s.io/v1beta2\nkind: SparkApplication\nmetadata:\n  name: preview-demo\n  namespace: spark\n  resourceVersion: old\nstatus:\n  applicationState:\n    state: FAILED\nspec:\n  image: spark:3.5\n"
	preview, err := svc.DryRunApplication(context.Background(), "spark", manifest, "alice")
	if err != nil || !preview.DryRunAccepted || preview.Name != "preview-demo" {
		t.Fatalf("unexpected dry-run result: %#v err=%v", preview, err)
	}
	if kube.String(kubernetes.created, "metadata", "resourceVersion") != "" || kube.String(kubernetes.created, "status", "applicationState", "state") != "" {
		t.Fatalf("server dry-run object retained immutable fields: %#v", kubernetes.created)
	}
	if kube.StringMap(kubernetes.created, "metadata", "annotations")[consoleOwnerAnnotation] != "alice" {
		t.Fatalf("dry-run did not annotate the requesting user: %#v", kubernetes.created)
	}
}

func TestPrepareCloneRemovesRuntimeState(t *testing.T) {
	object := runningObject()
	object["metadata"].(map[string]any)["resourceVersion"] = "42"
	object["metadata"].(map[string]any)["managedFields"] = []any{map[string]any{"f:executorState": map[string]any{"old-executor": map[string]any{}}}}
	object["metadata"].(map[string]any)["annotations"] = map[string]any{"kubectl.kubernetes.io/last-applied-configuration": "old manifest", consoleOwnerAnnotation: "old-user", "custom/config": "keep"}
	svc := New(config.Config{Namespaces: []string{"spark"}}, &fakeKubernetes{object: object}, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	preview, err := svc.PrepareApplication(context.Background(), "spark", "demo", "clone")
	if err != nil || preview.Name != "demo-copy" {
		t.Fatalf("unexpected prepared clone: %#v err=%v", preview, err)
	}
	var prepared kube.Object
	if err := yaml.Unmarshal([]byte(preview.ServerYAML), &prepared); err != nil {
		t.Fatal(err)
	}
	if kube.String(prepared, "metadata", "resourceVersion") != "" || kube.String(prepared, "status", "applicationState", "state") != "" || kube.String(prepared, "metadata", "name") != "demo-copy" {
		t.Fatalf("clone retained runtime state: %#v", prepared)
	}
	annotations := kube.StringMap(prepared, "metadata", "annotations")
	if annotations["kubectl.kubernetes.io/last-applied-configuration"] != "" || annotations[consoleOwnerAnnotation] != "" || annotations["custom/config"] != "keep" {
		t.Fatalf("clone has incorrect annotations: %#v", annotations)
	}
}

func TestDiagnosticRulesMatchMultipleAndFutureCodes(t *testing.T) {
	app := domain.SparkApplication{Namespace: "spark", Name: "demo", Diagnostics: []domain.ApplicationDiagnostic{
		{Code: "VOLUME_MOUNT", Summary: "Volume missing", Detail: "FailedMount: ConfigMap not found", Recommendation: "Check ConfigMap"},
		{Code: "FUTURE_DIAGNOSIS", Summary: "New diagnosis"},
	}}
	rule := domain.AlertRule{ID: "diagnostic", Name: "Diagnoses", Type: "diagnostic", Severity: "error"}
	alerts := evaluateRuleAlerts(rule, app, time.Now())
	if len(alerts) != 2 || alerts[0].ID == alerts[1].ID || alerts[0].Recommendation != "Check ConfigMap" {
		t.Fatalf("expected independent alerts for all diagnoses: %#v", alerts)
	}
	rule.DiagnosticCodes = []string{"VOLUME_MOUNT"}
	if selected := evaluateRuleAlerts(rule, app, time.Now()); len(selected) != 1 || selected[0].ID != alerts[0].ID {
		t.Fatalf("expected only selected diagnostic: %#v", selected)
	}
	rule.DiagnosticCodes = []string{"OOM"}
	if len(evaluateRuleAlerts(rule, app, time.Now())) != 0 {
		t.Fatal("unmatched codes must not create alerts")
	}
	if _, matched := evaluateRule(domain.AlertRule{Type: "unknown"}, app, time.Now()); matched {
		t.Fatal("unknown rule types must not create alerts")
	}
}

func TestEvaluateDiagnosticAlertsCollectsEventOnlyFailures(t *testing.T) {
	alerts := &fakeAlertStore{rules: []domain.AlertRule{{ID: "volumes", Name: "Volumes", Type: "diagnostic", DiagnosticCodes: []string{"VOLUME_MOUNT"}, Severity: "error", Enabled: true}}}
	kubernetes := &fakeKubernetes{object: runningObject(), events: []domain.KubernetesEvent{{Type: "Warning", Reason: "FailedMount", Message: "MountVolume: configmap not found", InvolvedObject: "demo-driver"}}}
	svc := New(config.Config{Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, alerts, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := svc.EvaluateAlerts(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if alerts.upserts != 1 {
		t.Fatalf("event-only mount failure was not evaluated: %d alerts", alerts.upserts)
	}
}

func TestDiagnosisRecognizesImagePullFailure(t *testing.T) {
	diagnostics := diagnoseApplication(domain.SparkApplication{State: "SUBMITTED", Events: []domain.KubernetesEvent{{Reason: "Failed", Message: "Error: ImagePullBackOff"}}})
	if len(diagnostics) != 1 || diagnostics[0].Code != "IMAGE_PULL" || diagnostics[0].Recommendation == "" {
		t.Fatalf("unexpected diagnostics: %#v", diagnostics)
	}
}

func TestSparkUIProxyTargetUsesDriverService(t *testing.T) {
	object := runningObject()
	object["status"].(map[string]any)["driverInfo"] = map[string]any{"podName": "demo-driver", "webUIServiceName": "demo-ui-svc", "webUIPort": float64(4040)}
	svc := New(config.Config{Namespaces: []string{"spark"}}, &fakeKubernetes{object: object}, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	target, err := svc.SparkUIProxyTarget(context.Background(), "spark", "demo")
	if err != nil || target != "http://demo-ui-svc.spark.svc:4040" {
		t.Fatalf("unexpected Spark UI target: %q err=%v", target, err)
	}
}

func TestEventLogDetection(t *testing.T) {
	object := completedObject()
	object["spec"].(map[string]any)["sparkConf"] = map[string]any{"spark.eventLog.enabled": "true", "spark.eventLog.dir": "s3a://spark-history/event-logs"}
	svc := New(config.Config{}, &fakeKubernetes{}, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if app := svc.mapApplication(object, nil, map[string]metrics.PodUsage{}); !app.EventLogEnabled {
		t.Fatal("expected EventLog-enabled application")
	}
}

func TestExecutorLogsValidateApplicationOwnership(t *testing.T) {
	object := runningObject()
	object["status"].(map[string]any)["executorState"] = map[string]any{"demo-exec-1": "RUNNING"}
	svc := New(config.Config{Namespaces: []string{"spark"}}, &fakeKubernetes{object: object}, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)), fakeLogSource{entries: []domain.LogEntry{{Line: "ready"}}})
	entries, err := svc.GetExecutorLogs(context.Background(), "spark", "demo", "demo-exec-1", time.Now().Add(-time.Hour), time.Now(), "forward", 100)
	if err != nil || len(entries) != 1 || entries[0].Line != "ready" {
		t.Fatalf("unexpected executor logs: %#v err=%v", entries, err)
	}
	if _, err := svc.GetExecutorLogs(context.Background(), "spark", "demo", "another-pod", time.Now().Add(-time.Hour), time.Now(), "forward", 100); err == nil {
		t.Fatal("expected unrelated pod to be rejected")
	}
}

func TestSummaryExcludesCompletedApplicationResources(t *testing.T) {
	kubernetes := &fakeKubernetes{object: completedObject()}
	store := &fakeStore{}
	svc := New(config.Config{ClusterName: "kubernetes", Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	summary, err := svc.Summary(context.Background(), time.Now().Add(-7*24*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if summary.Total != 1 || summary.ByState["COMPLETED"] != 1 {
		t.Fatalf("completed app must remain in status totals: %#v", summary)
	}
	if summary.Requested.CPU != 0 || summary.Requested.MemoryGiB != 0 || summary.Used.CPU != 0 || summary.NodePools.Pending != 0 {
		t.Fatalf("completed resources must not contribute to live capacity: %#v", summary)
	}
}

func TestSummaryDoesNotExpandAnEmptyNamespaceIntersection(t *testing.T) {
	svc := New(config.Config{ClusterName: "kubernetes", Namespaces: []string{"spark"}}, &fakeKubernetes{object: runningObject()}, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	summary, err := svc.SummaryForNamespaces(context.Background(), time.Now().Add(-time.Hour), time.Now(), []string{"removed-namespace"})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Total != 0 || summary.History.Submitted != 0 {
		t.Fatalf("an empty configured/authorized namespace intersection must not expand to all namespaces: %#v", summary)
	}
}

func TestSummaryExcludesHistoricalExecutorsOfRunningApplication(t *testing.T) {
	object := runningObject()
	status := object["status"].(map[string]any)
	status["executorState"] = map[string]any{
		"demo-exec-1": "FAILED",
		"demo-exec-2": "COMPLETED",
		"demo-exec-3": "RUNNING",
	}
	kubernetes := &fakeKubernetes{object: object, pods: []kube.Pod{
		{Name: "demo-driver", Namespace: "spark", Role: "driver", Phase: "RUNNING", Node: "worker-1", NodePool: "baseline", Request: domain.ResourceAmount{CPU: 1, MemoryGiB: 2}, Labels: map[string]string{"sparkoperator.k8s.io/app-name": "demo"}},
		{Name: "demo-exec-3", Namespace: "spark", Role: "executor", Phase: "RUNNING", Node: "worker-2", NodePool: "baseline", Request: domain.ResourceAmount{CPU: 2, MemoryGiB: 4}, Labels: map[string]string{"sparkoperator.k8s.io/app-name": "demo"}},
	}}
	svc := New(config.Config{ClusterName: "kubernetes", Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	summary, err := svc.Summary(context.Background(), time.Now().Add(-7*24*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if summary.Requested.CPU != 3 || summary.Requested.MemoryGiB != 6 {
		t.Fatalf("historical executors must not contribute to live requests: %#v", summary.Requested)
	}
	if summary.NodePools.Baseline != 1 || summary.NodePools.Pending != 0 {
		t.Fatalf("historical executors must not contribute to node pools: %#v", summary.NodePools)
	}
}

func TestDeleteTerminalApplicationAndAudit(t *testing.T) {
	kubernetes := &fakeKubernetes{object: completedObject()}
	store := &fakeStore{}
	svc := New(config.Config{Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	audit, err := svc.DeleteApplication(context.Background(), "spark", "demo", "alice", "cleanup")
	if err != nil || !kubernetes.deleted || audit.Operation != "DELETE" || audit.Result != "SUCCESS" || audit.Operator != "alice" {
		t.Fatalf("unexpected delete result: deleted=%v audit=%#v err=%v", kubernetes.deleted, audit, err)
	}
}

func TestDeleteRejectsRunningApplication(t *testing.T) {
	kubernetes := &fakeKubernetes{object: runningObject()}
	store := &fakeStore{}
	svc := New(config.Config{Namespaces: []string{"spark"}}, kubernetes, fakePrometheus{}, store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	audit, err := svc.DeleteApplication(context.Background(), "spark", "demo", "alice", "cleanup")
	if err == nil || kubernetes.deleted || audit.Operation != "DELETE" || audit.Result != "FAILED" {
		t.Fatalf("expected terminal-state guard, deleted=%v audit=%#v err=%v", kubernetes.deleted, audit, err)
	}
}

func TestCompletedApplicationNormalizesHistoricalFailedExecutor(t *testing.T) {
	svc := New(config.Config{ClusterName: "kubernetes", Namespaces: []string{"spark"}}, &fakeKubernetes{}, fakePrometheus{}, &fakeStore{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	app := svc.mapApplication(completedObject(), nil, map[string]metrics.PodUsage{})
	states := map[string]domain.ExecutorPod{}
	for _, executor := range app.Executors {
		states[executor.Name] = executor
	}
	failed := states["demo-exec-1"]
	if failed.State != "TERMINATED" || failed.RawState != "FAILED" {
		t.Fatalf("expected neutral presentation with raw state preserved, got %#v", failed)
	}
	if states["demo-exec-2"].State != "SUCCEEDED" {
		t.Fatalf("completed executor should be SUCCEEDED, got %#v", states["demo-exec-2"])
	}
}

func TestValidateTemplateRejectsSecretsAndDuplicateParameters(t *testing.T) {
	secret := domain.ApplicationTemplate{Name: "unsafe", Manifest: "apiVersion: v1\nkind: Secret\nstringData:\n  password: value\n"}
	if err := validateTemplate(secret); err == nil {
		t.Fatal("expected embedded Secret data to be rejected")
	}
	duplicate := domain.ApplicationTemplate{Name: "job", Manifest: "kind: SparkApplication", Parameters: []domain.TemplateParameter{{Name: "image", Type: "string"}, {Name: "image", Type: "string"}}}
	if err := validateTemplate(duplicate); err == nil {
		t.Fatal("expected duplicate parameters to be rejected")
	}
}

func TestEvaluateRuleDetectsFailureAndLongPending(t *testing.T) {
	now := time.Now().UTC()
	failed := domain.SparkApplication{Namespace: "spark", Name: "failed-job", State: "FAILED", CreatedAt: now.Add(-time.Hour).Format(time.RFC3339), ErrorMessage: "image pull failed"}
	alert, matched := evaluateRule(domain.AlertRule{ID: "failure", Name: "Failures", Type: "failure", Severity: "error"}, failed, now)
	if !matched || alert.Fingerprint == "" || len(alert.Evidence) == 0 {
		t.Fatalf("unexpected failure alert: %#v", alert)
	}
	pending := domain.SparkApplication{Namespace: "spark", Name: "waiting-job", State: "SUBMITTED", CreatedAt: now.Add(-20 * time.Minute).Format(time.RFC3339)}
	if _, matched := evaluateRule(domain.AlertRule{ID: "pending", Name: "Pending", Type: "pending", Severity: "warning", ThresholdMinutes: 10}, pending, now); !matched {
		t.Fatal("expected long-pending alert")
	}
}

func TestEvaluateAlertsSendsPersistedTimestampsOnEveryMatch(t *testing.T) {
	payloads := make(chan domain.Alert, 2)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var alert domain.Alert
		if err := json.NewDecoder(r.Body).Decode(&alert); err != nil {
			t.Errorf("decode webhook payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		payloads <- alert
		w.WriteHeader(http.StatusNoContent)
	}))
	defer webhook.Close()

	object := runningObject()
	status := object["status"].(map[string]any)
	status["applicationState"] = map[string]any{"state": "FAILED", "errorMessage": "driver exited"}
	alerts := &fakeDurableAlerts{fakeAlertStore: fakeAlertStore{rules: []domain.AlertRule{{ID: "rule-1", Name: "Failures", Type: "failure", Severity: "error", Enabled: true, NotifyWebhook: true}}}}
	svc := New(config.Config{ClusterName: "kubernetes", Namespaces: []string{"spark"}, AlertWebhookURL: webhook.URL, AlertWebhookTimeout: time.Second}, &fakeKubernetes{object: object}, fakePrometheus{}, alerts, slog.New(slog.NewTextHandler(io.Discard, nil)))

	receive := func() domain.Alert {
		t.Helper()
		select {
		case alert := <-payloads:
			return alert
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for alert webhook")
			return domain.Alert{}
		}
	}
	if err := svc.EvaluateAlerts(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.DrainAlertWebhooks(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := receive()
	if first.FirstSeenAt == "" || first.LastSeenAt == "" {
		t.Fatalf("expected persisted timestamps in first webhook, got %#v", first)
	}
	if err := svc.EvaluateAlerts(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.DrainAlertWebhooks(context.Background()); err != nil {
		t.Fatal(err)
	}
	second := receive()
	if second.FirstSeenAt != first.FirstSeenAt || second.LastSeenAt == first.LastSeenAt {
		t.Fatalf("expected stable firstSeenAt and refreshed lastSeenAt, first=%#v second=%#v", first, second)
	}
}

type pinnedStore struct{ fakeStore }

func (*pinnedStore) GetApplicationSnapshotByID(ctx context.Context, ns, id string) (domain.SparkApplication, error) {
	return domain.SparkApplication{ID: id, Name: "demo", Namespace: ns}, nil
}

func TestBatchPreviewDoesNotFetchMetricsAndRejectsReplacement(t *testing.T) {
	k := &fakeKubernetes{object: runningObject()}
	svc := New(config.Config{Namespaces: []string{"spark"}}, k, nil, &pinnedStore{}, slog.Default())
	ctx := context.Background()
	rows, err := svc.BatchPreview(ctx, "kill", []domain.BatchActionItem{{Namespace: "spark", Name: "demo", UID: "uid-1"}})
	if err != nil || len(rows) != 1 || !rows[0].Allowed || rows[0].UID != "uid-1" {
		t.Fatal(rows, err)
	}
	k.object["metadata"].(map[string]any)["uid"] = "uid-2"
	result, err := svc.BatchExecute(ctx, "kill", "tester", "", rows)
	if err != nil || result.Items[0].Result != "FAILED" || k.driverTerminated || k.restartDisabled {
		t.Fatal(result, err)
	}
}

func TestSectionOmitsHeavyFields(t *testing.T) {
	k := &fakeKubernetes{object: runningObject()}
	svc := New(config.Config{Namespaces: []string{"spark"}}, k, fakePrometheus{}, &fakeStore{}, slog.Default())
	for _, part := range []string{"summary", "events", "yaml"} {
		app, e := svc.ApplicationSection(context.Background(), "spark", "demo", part)
		if e != nil || len(app.Logs) > 0 || len(app.Metrics) > 0 || (app.YAML != "") != (part == "yaml") {
			t.Fatal(part, e, app)
		}
	}
}
