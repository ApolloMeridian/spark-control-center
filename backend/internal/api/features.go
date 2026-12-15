package api

import (
	"fmt"
	"net/http"
	"strings"
)

// Classify the registered pattern, never raw path segments supplied by users.
func (s *Server) featureGate(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		var key string
		switch {
		case strings.Contains(pattern, "/v1/templates"):
			key = "templates"
		case strings.Contains(pattern, "/v1/alert"), strings.HasSuffix(pattern, "/diagnostics/fingerprints"):
			key = "alerts"
		case strings.HasSuffix(pattern, "/v1/audit"):
			key = "audit"
		case strings.Contains(pattern, "/applications/batch/"):
			key = "batchOperations"
		case strings.Contains(pattern, "/applications/{name}/spark-ui"):
			key = "sparkUi"
		case strings.Contains(pattern, "/executors/{pod}/logs"):
			key = "executorLogs"
		case strings.HasSuffix(pattern, "/kill"):
			key = "kill"
		case strings.HasPrefix(pattern, "DELETE /v1/namespaces/"):
			key = "delete"
		case strings.HasPrefix(pattern, "POST /v1/namespaces/"), strings.HasSuffix(pattern, "/prepare"):
			key = "submit"
		}
		if key != "" && !s.config.Feature(key) {
			s.writeError(w, 403, fmt.Errorf("%s disabled", key))
			return
		}
		mux.ServeHTTP(w, r)
	})
}
