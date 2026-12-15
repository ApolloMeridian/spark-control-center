package api

import (
	"context"
	"fmt"
	"net/http"
	"spark-control-center/backend/internal/domain"
	"time"
)

func (s *Server) capacity(w http.ResponseWriter, r *http.Request) {
	from, to, err := s.historyRange(r)
	v := r.URL.Query()
	user := currentUser(r)
	f := domain.CapacityFilter{From: from, To: to, User: user, Namespaces: user.Namespaces, Owner: v.Get("owner"), Image: v.Get("image"), Source: v.Get("source"), Workflow: v.Get("workflow")}
	if err != nil || to.Sub(from) > 91*24*time.Hour || len(f.Owner)+len(f.Image)+len(f.Workflow) > 1024 || (f.Source != "" && f.Source != "direct" && f.Source != "workflow") {
		s.writeError(w, 400, fmt.Errorf("invalid capacity filter or range (maximum 91 days)"))
		return
	}
	if ns := v.Get("namespace"); ns != "" {
		if !s.requireNamespace(w, user, ns) {
			return
		}
		f.Namespaces = []string{ns}
	}
	if (f.Source != "" || f.Workflow != "") && !user.Can("workflowsRead") {
		s.writeError(w, 403, fmt.Errorf("workflow access required"))
		return
	}
	reader, ok := s.service.(interface {
		Capacity(context.Context, domain.CapacityFilter) (domain.CapacityReport, error)
	})
	if !ok {
		s.writeError(w, 503, fmt.Errorf("capacity unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	data, err := reader.Capacity(ctx, f)
	if err != nil {
		s.writeServiceError(w, err)
		return
	}
	s.writeJSON(w, 200, data)
}
