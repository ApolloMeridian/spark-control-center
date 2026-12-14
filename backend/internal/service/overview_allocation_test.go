package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"spark-control-center/backend/internal/config"
	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
)

func allocationNode(name, pool string) kube.Object {
	return kube.Object{
		"metadata": map[string]any{"name": name, "labels": map[string]any{"pool": pool}},
		"status": map[string]any{
			"capacity":    map[string]any{"cpu": "8", "memory": "32Gi"},
			"allocatable": map[string]any{"cpu": "7", "memory": "30Gi"},
		},
	}
}

func units(cpu, memory float64) domain.ResourceAmount {
	return domain.ResourceAmount{CPU: cpu, MemoryGiB: memory}
}

func TestPoolAllocationSeparatesPoolsAndRespectsCallerScope(t *testing.T) {
	cfg := config.Config{OverviewFixedLabels: map[string]string{"pool": "static"}, OverviewElasticLabels: []map[string]string{{"pool": "dynamic"}}}
	nodes := classifyOverviewNodes([]kube.Object{
		allocationNode("fixed", "static"), allocationNode("auto", "dynamic"), allocationNode("excluded", "system"),
	}, cfg)
	req := &kube.PoolRequests{
		ByNode: map[string]domain.ResourceAmount{"fixed": units(5, 10), "auto": units(6, 17), "excluded": units(10, 20)},
		Spark: map[kube.PodBinding]domain.ResourceAmount{
			{Namespace: "a", Name: "driver", Node: "fixed"}:  units(2, 4),
			{Namespace: "b", Name: "driver", Node: "fixed"}:  units(1, 2),
			{Namespace: "a", Name: "executor", Node: "auto"}: units(4, 16),
		},
	}
	nodes.allocate(req, map[string]domain.ResourceAmount{"fixed": units(3, 5), "excluded": units(100, 200)}, nil)
	app := domain.SparkApplication{Namespace: "a", State: "RUNNING", DriverPod: "driver", DriverNode: "fixed",
		Driver:    domain.PodResource{Request: units(10, 10), Current: new(domain.ResourceAmount)},
		Executors: []domain.ExecutorPod{{Name: "executor", Node: "auto", RawState: "PENDING"}}}
	hidden := domain.SparkApplication{Namespace: "b", State: "RUNNING", DriverPod: "driver", DriverNode: "fixed"}
	scoped := nodes.summarize([]domain.SparkApplication{app, app})
	fixed, elastic := scoped.Fixed.Allocation, scoped.Elastic.Allocation
	if *fixed.Capacity != units(8, 32) || *fixed.NodeUsed != units(3, 5) || fixed.SystemReserved != units(1, 2) ||
		scoped.Fixed.Requested != units(2, 4) || fixed.OtherRequested != units(3, 6) || *fixed.Remaining != units(2, 20) {
		t.Fatalf("fixed %+v allocation %+v", scoped.Fixed, fixed)
	}
	if elastic.NodeUsed != nil || scoped.Elastic.Requested != units(4, 16) || elastic.OtherRequested != units(2, 1) ||
		*elastic.Remaining != units(1, 13) || elastic.SystemReserved != units(1, 2) {
		t.Fatalf("elastic %+v allocation %+v", scoped.Elastic, elastic)
	}
	admin := nodes.summarize([]domain.SparkApplication{app, hidden})
	if admin.Fixed.Requested != units(3, 6) || admin.Fixed.Allocation.OtherRequested != units(2, 4) ||
		*admin.Fixed.Allocation.Remaining != *fixed.Remaining || fixed.OtherRequested != units(3, 6) {
		t.Fatal("user scope changed the shared snapshot or free capacity")
	}
}

func TestVirtualBudgetIsSharedAndNeverUsesAdvertisedCapacity(t *testing.T) {
	tke := allocationNode("eklet", "elastic")
	tke["metadata"].(map[string]any)["labels"].(map[string]any)["node.kubernetes.io/instance-type"] = "eklet"
	cfg := config.Config{OverviewElasticLabels: []map[string]string{{"pool": "elastic"}}, OverviewVirtualLabels: []map[string]string{{"pool": "virtual"}}}
	nodes := classifyOverviewNodes([]kube.Object{tke, allocationNode("virtual2", "virtual"), allocationNode("physical", "elastic")}, cfg)
	req := &kube.PoolRequests{ByNode: map[string]domain.ResourceAmount{"eklet": units(2, 6), "virtual2": units(1, 4), "physical": units(2, 4)}}
	nodes.allocate(req, nil, nil)
	if a := nodes.elastic; a.Remaining != nil || a.Capacity != nil || a.OtherRequested != units(5, 14) || a.SystemReserved != units(1, 2) {
		t.Fatalf("unbounded virtual nodes: %+v", a)
	}
	quota := units(10, 40)
	nodes.allocate(req, nil, &quota)
	if *nodes.elastic.Capacity != units(18, 72) || *nodes.elastic.Remaining != units(12, 56) {
		t.Fatalf("mixed pool: %+v", nodes.elastic)
	}
}

func TestRemainingExcludesCordonAndNotReadyAndClampsPerNode(t *testing.T) {
	cordoned := allocationNode("cordoned", "")
	cordoned["spec"] = map[string]any{"unschedulable": true}
	down := allocationNode("down", "")
	down["status"].(map[string]any)["conditions"] = []any{map[string]any{"type": "Ready", "status": "Unknown"}}
	nodes := classifyOverviewNodes([]kube.Object{cordoned, down, allocationNode("full", ""), allocationNode("free", "")}, config.Config{})
	nodes.allocate(&kube.PoolRequests{ByNode: map[string]domain.ResourceAmount{"cordoned": units(1, 4), "full": units(10, 31)}}, nil, nil)
	if *nodes.fixed.Remaining != units(7, 30) || nodes.fixed.Unschedulable != units(13, 56) || nodes.fixed.OtherRequested != units(11, 35) {
		t.Fatalf("invalid headroom %+v", nodes.fixed)
	}
}

type unavailableInventory struct{ fakeKubernetes }

func (*unavailableInventory) ListPoolRequests(context.Context) (*kube.PoolRequests, error) {
	return nil, errors.New("forbidden")
}

func TestPoolReadFailureFallsBackToSparkOnly(t *testing.T) {
	nodes := classifyOverviewNodes([]kube.Object{allocationNode("fixed", "")}, config.Config{})
	svc := New(config.Config{}, &unavailableInventory{}, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.collectPoolAllocation(context.Background(), nodes)
	got := nodes.summarize([]domain.SparkApplication{{State: "RUNNING", DriverNode: "fixed", Driver: domain.PodResource{Request: units(1, 4)}}})
	if got.Fixed.Allocation != nil || got.Fixed.Requested != units(1, 4) {
		t.Fatalf("fallback: %+v", got)
	}
}
