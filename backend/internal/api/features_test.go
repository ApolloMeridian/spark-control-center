package api

import (
	"net/http"
	"net/http/httptest"
	"spark-control-center/backend/internal/config"
	"testing"
)

func TestDisabledFeaturesBlockDirectRequests(t *testing.T) {
	for _, tc := range []struct{ flag, pattern, method, path string }{
		{"kill", "POST /v1/namespaces/{namespace}/applications/{name}/kill", "POST", "/v1/namespaces/spark/applications/demo/kill"},
		{"delete", "DELETE /v1/namespaces/{namespace}/applications/{name}", "DELETE", "/v1/namespaces/spark/applications/demo"},
		{"batchOperations", "POST /v1/applications/batch/execute", "POST", "/v1/applications/batch/execute"},
		{"alerts", "GET /v1/alerts", "GET", "/v1/alerts"},
		{"templates", "GET /v1/templates", "GET", "/v1/templates"},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc(tc.pattern, func(http.ResponseWriter, *http.Request) { t.Fatal("disabled handler invoked") })
		s := Server{config: config.Config{Features: map[string]bool{tc.flag: false}}}
		w := httptest.NewRecorder()
		s.featureGate(mux).ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != 403 {
			t.Fatal(tc, w.Code)
		}
	}
}
