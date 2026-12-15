package service

import (
	"context"
	"fmt"
	"regexp"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
	"time"
)

var consoleEngine = regexp.MustCompile(`^kyuubi-.*-console-([a-f0-9]{32})-.*-driver$`)

func engineRequests(pods []kube.EnginePod, ns string) map[string]domain.EngineUsage {
	identities := map[string]string{}
	for _, p := range pods {
		if p.Namespace == ns && p.Role == "driver" {
			if m := consoleEngine.FindStringSubmatch(p.Name); m != nil {
				identities[p.Selector] = m[1]
			}
		}
	}
	out := map[string]domain.EngineUsage{}
	for _, p := range pods {
		key := identities[p.Selector]
		if p.Namespace != ns || key == "" {
			continue
		}
		row := out[key]
		switch p.Role {
		case "driver":
			row.Engines++
		case "executor":
			row.Executors++
		default:
			continue
		}
		addResources(&row.Request, p.Request)
		out[key] = row
	}
	return out
}

func (s *Service) collectCapacity(ctx context.Context) {
	db, ok := s.audits.(interface {
		SampleCapacity(context.Context, []string, int, map[string]*domain.PoolAllocation, map[string]domain.EngineUsage) error
	})
	if !ok {
		return
	}
	timer := time.NewTimer(8 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			pools := map[string]*domain.PoolAllocation{}
			var engines map[string]domain.EngineUsage
			if n := s.overviewNodes.Load(); n != nil && time.Since(n.collected) < 75*time.Second {
				pools["fixed"], pools["elastic"] = n.fixed, n.elastic
				engines = n.engines
			}
			step, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := db.SampleCapacity(step, s.config.Namespaces, s.config.OverviewRetentionDays, pools, engines)
			cancel()
			if err != nil && ctx.Err() == nil {
				s.logger.Warn("capacity sampling failed", "error", err)
			}
			timer.Reset(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute + 8*time.Second)))
		}
	}
}
func (s *Service) Capacity(ctx context.Context, f domain.CapacityFilter) (domain.CapacityReport, error) {
	db, ok := s.audits.(interface {
		Capacity(context.Context, domain.CapacityFilter) (domain.CapacityReport, error)
	})
	if !ok {
		return domain.CapacityReport{}, fmt.Errorf("capacity history unavailable")
	}
	f.Namespaces = allowedNamespaces(s.config.Namespaces, f.Namespaces)
	f.SQL = s.config.SQLEnabled && f.User.Can("sqlQuery")
	data, err := db.Capacity(ctx, f)
	data.RetentionDays = s.config.OverviewRetentionDays
	return data, err
}
