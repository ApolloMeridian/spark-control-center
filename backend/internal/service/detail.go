package service

import (
	"context"
	"encoding/json"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
	metrics "spark-control-center/backend/internal/prometheus"
)

func (s *Service) GetApplication(ctx context.Context, namespace, name string) (domain.SparkApplication, error) {
	return s.ApplicationSection(ctx, namespace, name, "full")
}

func (s *Service) ApplicationSection(ctx context.Context, namespace, name, section string) (domain.SparkApplication, error) {
	full := section == "full"
	if !s.config.NamespaceAllowed(namespace) {
		return domain.SparkApplication{}, &kube.APIError{StatusCode: 403, Message: "namespace is not configured for this service"}
	}
	object, snapshot, err := s.resolveApplication(ctx, namespace, name)
	if err != nil {
		return domain.SparkApplication{}, err
	}
	if snapshot != nil {
		if !full {
			snapshot.Logs = []string{}
			snapshot.Metrics = []domain.MetricPoint{}
			if section != "events" {
				snapshot.Events = []domain.KubernetesEvent{}
			}
			if section != "yaml" {
				snapshot.YAML = ""
			}
		}
		return *snapshot, nil
	}
	name = kube.String(object, "metadata", "name")
	var app domain.SparkApplication
	var projected bool
	if !full {
		if index, ok := s.audits.(interface {
			LiveProjection(context.Context, string, string) (domain.SparkApplication, bool, error)
		}); ok {
			app, projected, err = index.LiveProjection(ctx, namespace, kube.String(object, "metadata", "uid"))
			if err != nil {
				return app, err
			}
			if projected && app.State != normalizedState(kube.String(object, "status", "applicationState", "state")) {
				projected = false
			}
		}
	}
	var related []kube.Pod
	if !projected || full || section == "events" {
		pods, e := s.kubernetes.ListPods(ctx, namespace)
		if e != nil {
			return domain.SparkApplication{}, e
		}
		related = relatedPods(object, pods)
	}
	if !projected {
		usage := map[string]metrics.PodUsage{}
		var history []domain.MetricPoint
		if full || section == "summary" {
			var metricsErr error
			usage, history, metricsErr = s.prometheus.Usage(ctx, namespace, applicationPodNames(object, related))
			if metricsErr != nil {
				s.logger.Warn("Prometheus application query failed", "namespace", namespace, "application", name, "error", metricsErr)
			}
		}
		app = s.mapApplication(object, related, usage)
		if full && history != nil {
			app.Metrics = history
		}
	}
	if full || section == "events" {
		allEvents, eventErr := s.kubernetes.ListEvents(ctx, namespace)
		if eventErr != nil && !full {
			return app, eventErr
		}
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

	}
	if !full {
		if section == "yaml" {
			raw, _ := json.MarshalIndent(object, "", "  ")
			app.YAML = string(raw)
		}
		app.Diagnostics = diagnoseApplication(app)
		app.Lifecycle = buildLifecycle(app)
		return app, nil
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
