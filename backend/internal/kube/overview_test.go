package kube

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"spark-control-center/backend/internal/domain"
)

func TestPoolRequestsUseScheduledNonterminalPodsAcrossPages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/pods" || q.Get("limit") != "100" || q.Get("labelSelector") != "" || q.Get("fieldSelector") != "spec.nodeName!=,status.phase!=Succeeded,status.phase!=Failed" {
			t.Errorf("unexpected request %s", r.URL)
		}
		if q.Get("continue") == "" {
			fmt.Fprint(w, `{"metadata":{"continue":"next/+","resourceVersion":"8"},"items":[
              {"metadata":{"namespace":"spark","name":"driver","labels":{"spark-role":"driver"}},
               "spec":{"nodeName":"a","initContainers":[
                 {"name":"sidecar","restartPolicy":"Always","resources":{"requests":{"cpu":"500m","memory":"1Gi"}}},
                 {"name":"prepare","resources":{"requests":{"cpu":"3","memory":"1Gi"}}}],
                 "containers":[{"name":"driver","resources":{"requests":{"cpu":"2","memory":"4Gi"}}}],
                 "overhead":{"cpu":"250m","memory":"512Mi"}},"status":{"phase":"Pending"}},
              {"spec":{"nodeName":"a","resources":{"requests":{"cpu":"16"}}},"status":{"phase":"Succeeded"}},
              {"spec":{"nodeName":"a","resources":{"requests":{"cpu":"32"}}},"status":{"phase":"Failed"}},
              {"spec":{"resources":{"requests":{"cpu":"64"}}},"status":{"phase":"Pending"}}
            ]}`)
			return
		}
		if q.Get("continue") != "next/+" {
			t.Errorf("continuation %v", q)
		}
		fmt.Fprint(w, `{"metadata":{"resourceVersion":"8"},"items":[
          {"metadata":{"namespace":"system","name":"driver","labels":{"spark-role":"driver"}},
           "spec":{"nodeName":"a","resources":{"requests":{"cpu":"1"}},"containers":[{"name":"main","resources":{"requests":{"cpu":"250m","memory":"1Gi"}}}]},
           "status":{"phase":"Running","containerStatuses":[{"name":"main","allocatedResources":{"memory":"2Gi"}}]}},
          {"spec":{"nodeName":"b","containers":[{"resources":{"requests":{"cpu":"1"}}},{"resources":{"requests":{"cpu":"2"}}}]}}
        ]}`)
	}))
	defer srv.Close()
	client := Client{baseURL: srv.URL, http: srv.Client(), token: "token", allowedLookup: map[string]bool{"spark": true}}
	result, err := client.ListPoolRequests(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.ByNode) != 2 || result.ByNode["a"] != (domain.ResourceAmount{CPU: 4.75, MemoryGiB: 7.5}) || result.ByNode["b"].CPU != 3 ||
		len(result.Spark) != 1 || result.Spark[PodBinding{"spark", "driver", "a"}] != (domain.ResourceAmount{CPU: 3.75, MemoryGiB: 5.5}) {
		t.Fatalf("unexpected snapshot: %+v", result)
	}
}

func TestPoolRequestsDiscardPartialListAndReadMetricsIndependently(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apis/metrics.k8s.io/v1beta1/nodes" {
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"a"},"usage":{"cpu":"500000000n","memory":"524288Ki"}},{"metadata":{"name":"b"},"usage":{"cpu":"1"}}]}`)
		} else if r.URL.Query().Get("continue") == "" {
			fmt.Fprint(w, `{"metadata":{"continue":"next"},"items":[{"spec":{"nodeName":"a"}}]}`)
		} else {
			w.WriteHeader(http.StatusGone)
		}
	}))
	defer srv.Close()
	client := Client{baseURL: srv.URL, http: srv.Client(), token: "token"}
	if result, err := client.ListPoolRequests(context.Background()); err == nil || result != nil {
		t.Fatalf("published partial snapshot %+v", result)
	}
	usage, err := client.ListNodeUsage(context.Background())
	if err != nil || len(usage) != 1 || usage["a"] != (domain.ResourceAmount{CPU: .5, MemoryGiB: .5}) {
		t.Fatalf("usage=%v err=%v", usage, err)
	}
}
