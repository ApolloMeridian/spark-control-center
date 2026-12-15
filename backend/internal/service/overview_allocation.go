package service

import (
	"context"
	"math"
	"time"

	"spark-control-center/backend/internal/domain"
	"spark-control-center/backend/internal/kube"
)

type nodeBudget struct {
	capacity, allocatable domain.ResourceAmount
	virtual, blocked      bool
}

func readNodeBudget(node kube.Object) nodeBudget {
	read := func(field string) domain.ResourceAmount {
		cpu := kube.ParseCPU(kube.String(node, "status", field, "cpu"))
		memory := kube.ParseMemoryGiB(kube.String(node, "status", field, "memory"))
		if !(cpu > 0) || math.IsInf(cpu, 0) {
			cpu = 0
		}
		if !(memory > 0) || math.IsInf(memory, 0) {
			memory = 0
		}
		return domain.ResourceAmount{CPU: cpu, MemoryGiB: memory}
	}
	b := nodeBudget{capacity: read("capacity"), allocatable: read("allocatable"), blocked: kube.String(node, "spec", "unschedulable") == "true"}
	conditions, _ := kube.Slice(node, "status", "conditions")
	for _, raw := range conditions {
		cond, _ := raw.(map[string]any)
		if kube.String(cond, "type") == "Ready" && kube.String(cond, "status") != "True" {
			b.blocked = true
		}
	}
	return b
}

func (s *Service) collectPoolAllocation(ctx context.Context, nodes *overviewNodeSnapshot) {
	scan, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	requests, err := s.kubernetes.ListPoolRequests(scan)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Warn("overview Pod requests unavailable; showing Spark only", "error", err)
		}
		return
	}
	metrics, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	usage, err := s.kubernetes.ListNodeUsage(metrics)
	if err != nil {
		s.logger.Debug("overview node usage unavailable", "error", err)
	}
	nodes.allocate(requests, usage, s.config.OverviewVirtualBudget)
	if s.config.SQLEnabled && s.config.OverviewSQLNamespace != "" {
		nodes.engines = engineRequests(requests.EnginePods, s.config.OverviewSQLNamespace)
	}
}

func difference(a, b domain.ResourceAmount) domain.ResourceAmount {
	return domain.ResourceAmount{CPU: max(0, a.CPU-b.CPU), MemoryGiB: max(0, a.MemoryGiB-b.MemoryGiB)}
}

type poolBudget struct {
	allocation                domain.PoolAllocation
	capacity, remaining, used domain.ResourceAmount
	incomplete, missingUsage  bool
}

func (p *poolBudget) account(b nodeBudget, requested domain.ResourceAmount) {
	if b.allocatable.CPU <= 0 || b.allocatable.MemoryGiB <= 0 ||
		b.capacity.CPU < b.allocatable.CPU || b.capacity.MemoryGiB < b.allocatable.MemoryGiB {
		p.incomplete = true
		return
	}
	addResources(&p.capacity, b.capacity)
	addResources(&p.allocation.SystemReserved, difference(b.capacity, b.allocatable))
	// Clamp per node so an overcommitted node cannot consume another's headroom.
	free := difference(b.allocatable, requested)
	if b.blocked {
		addResources(&p.allocation.Unschedulable, free)
	} else {
		addResources(&p.remaining, free)
	}
}

func (p *poolBudget) finish() *domain.PoolAllocation {
	if !p.incomplete {
		p.allocation.Capacity = &p.capacity
		p.allocation.Remaining = &p.remaining
	}
	if !p.missingUsage {
		p.allocation.NodeUsed = &p.used
	}
	return &p.allocation
}

func (nodes *overviewNodeSnapshot) allocate(requests *kube.PoolRequests, usage map[string]domain.ResourceAmount, quota *domain.ResourceAmount) {
	var fixed, elastic poolBudget
	var virtualRequests domain.ResourceAmount
	var hasVirtual, readyVirtual bool
	for name, b := range nodes.budgets {
		p := &fixed
		if nodes.elasticByNode[name] {
			p = &elastic
		}
		requested := requests.ByNode[name]
		addResources(&p.allocation.OtherRequested, requested)
		if used, ok := usage[name]; ok {
			addResources(&p.used, used)
		} else {
			p.missingUsage = true
		}
		if b.virtual {
			hasVirtual = true
			readyVirtual = readyVirtual || !b.blocked
			addResources(&virtualRequests, requested)
		} else {
			p.account(b, requested)
		}
	}
	if hasVirtual {
		if quota == nil {
			elastic.incomplete = true
		} else {
			// One shared provider quota, regardless of virtual node count.
			elastic.account(nodeBudget{capacity: *quota, allocatable: *quota, blocked: !readyVirtual}, virtualRequests)
		}
	}
	nodes.fixed = fixed.finish()
	nodes.elastic = elastic.finish()
	nodes.sparkRequests = requests.Spark
}

// Everything outside the caller's visible Spark applications stays anonymous.
func allocationForUser(base *domain.PoolAllocation, spark domain.ResourceAmount) *domain.PoolAllocation {
	if base == nil {
		return nil
	}
	a := *base
	a.OtherRequested = difference(a.OtherRequested, spark)
	return &a
}
