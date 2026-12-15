package service

import (
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
	"testing"
)

func TestEngineRequests(t *testing.T) {
	const id = "b2ce7a245164831bd5e85c710cf3ea92"
	req := domain.ResourceAmount{CPU: 2}
	m := engineRequests([]kube.EnginePod{
		{Name: "exec", Role: "executor", Namespace: "sql", Selector: "one", Request: req},
		{Name: "exec", Role: "executor", Namespace: "other", Selector: "one", Request: req},
		{Name: "kyuubi-user-spark-sql-console-" + id + "-default-engine-driver", Role: "driver", Selector: "one", Namespace: "sql", Request: req},
		{Name: "unrelated", Role: "driver", Selector: "two", Namespace: "sql", Request: req},
	}, "sql")
	if len(m) != 1 || m[id].Executors != 1 || m[id].Request.CPU != 4 {
		t.Fatal(m)
	}
}
