package kube

import (
	"context"
	"fmt"
	"net/url"

	"spark-control-center/backend/internal/domain"
)

// Retain just node totals and bindings for Spark Pods in configured namespaces.
type PoolRequests struct {
	EnginePods []EnginePod
	ByNode     map[string]domain.ResourceAmount
	Spark      map[PodBinding]domain.ResourceAmount
}

type EnginePod struct {
	Namespace, Name, Role, Selector string
	Request                         domain.ResourceAmount
}
type PodBinding struct{ Namespace, Name, Node string }

type quantities struct{ CPU, Memory string }

func (q quantities) amount() domain.ResourceAmount {
	return domain.ResourceAmount{CPU: ParseCPU(q.CPU), MemoryGiB: ParseMemoryGiB(q.Memory)}
}

type resources struct{ Requests quantities }
type containerRequest struct {
	Name, RestartPolicy string
	Resources           resources
}
type containerAllocation struct {
	Name               string
	AllocatedResources quantities
	Resources          resources
}

// Decode only scheduling fields. Never cache Pod manifests, env, or annotations.
type poolPod struct {
	Metadata struct {
		Namespace, Name string
		Labels          struct {
			Role     string `json:"spark-role"`
			Selector string `json:"spark-app-selector"`
		}
	}
	Spec struct {
		NodeName                   string
		Containers, InitContainers []containerRequest
		Resources                  resources
		Overhead                   quantities
	}
	Status struct {
		Phase                                    string
		ContainerStatuses, InitContainerStatuses []containerAllocation
	}
}

func sum(a, b domain.ResourceAmount) domain.ResourceAmount {
	return domain.ResourceAmount{CPU: a.CPU + b.CPU, MemoryGiB: a.MemoryGiB + b.MemoryGiB}
}
func peak(a, b domain.ResourceAmount) domain.ResourceAmount {
	return domain.ResourceAmount{CPU: max(a.CPU, b.CPU), MemoryGiB: max(a.MemoryGiB, b.MemoryGiB)}
}

func (p *poolPod) effectiveRequest() domain.ResourceAmount {
	// During in-place resizing, the old allocation may still be in use.
	allocated := make(map[string]domain.ResourceAmount)
	for _, statuses := range [][]containerAllocation{p.Status.ContainerStatuses, p.Status.InitContainerStatuses} {
		for _, s := range statuses {
			allocated[s.Name] = peak(s.AllocatedResources.amount(), s.Resources.Requests.amount())
		}
	}
	var running, initPeak domain.ResourceAmount
	for _, c := range p.Spec.InitContainers {
		req := c.Resources.Requests.amount()
		if c.RestartPolicy == "Always" {
			running = sum(running, peak(req, allocated[c.Name]))
			initPeak = peak(initPeak, running)
		} else {
			initPeak = peak(initPeak, sum(running, req))
		}
	}
	for _, c := range p.Spec.Containers {
		running = sum(running, peak(c.Resources.Requests.amount(), allocated[c.Name]))
	}
	request := peak(running, initPeak)
	if q := p.Spec.Resources.Requests; q.CPU != "" {
		request.CPU = ParseCPU(q.CPU)
	}
	if q := p.Spec.Resources.Requests; q.Memory != "" {
		request.MemoryGiB = ParseMemoryGiB(q.Memory)
	}
	return sum(request, p.Spec.Overhead.amount())
}

func (c *Client) ListPoolRequests(ctx context.Context) (*PoolRequests, error) {
	result := &PoolRequests{ByNode: map[string]domain.ResourceAmount{}, Spark: map[PodBinding]domain.ResourceAmount{}}
	q := url.Values{"limit": {"100"}, "fieldSelector": {"spec.nodeName!=,status.phase!=Succeeded,status.phase!=Failed"}}
	_, err := listPages(ctx, c, "/api/v1/pods", q, func(pods []poolPod) {
		for i := range pods {
			p := &pods[i]
			node := p.Spec.NodeName
			if node == "" || p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed" {
				continue
			}
			req := p.effectiveRequest()
			result.ByNode[node] = sum(result.ByNode[node], req)
			if p.Metadata.Labels.Selector != "" && p.Metadata.Labels.Role != "" {
				result.EnginePods = append(result.EnginePods, EnginePod{p.Metadata.Namespace, p.Metadata.Name, p.Metadata.Labels.Role, p.Metadata.Labels.Selector, req})
			}
			if p.Metadata.Labels.Role != "" && c.allowedLookup[p.Metadata.Namespace] {
				result.Spark[PodBinding{p.Metadata.Namespace, p.Metadata.Name, node}] = req
			}
		}
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) ListNodeUsage(ctx context.Context) (map[string]domain.ResourceAmount, error) {
	var response struct {
		Items []struct {
			Metadata struct{ Name string }
			Usage    quantities
		}
	}
	if err := c.doJSON(ctx, "GET", "/apis/metrics.k8s.io/v1beta1/nodes", nil, &response); err != nil {
		return nil, err
	}
	usage := make(map[string]domain.ResourceAmount, len(response.Items))
	for _, item := range response.Items {
		if item.Usage.CPU != "" && item.Usage.Memory != "" {
			usage[item.Metadata.Name] = item.Usage.amount()
		}
	}
	if len(usage) == 0 {
		return nil, fmt.Errorf("no node metrics available")
	}
	return usage, nil
}
