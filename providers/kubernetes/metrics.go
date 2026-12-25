package kubernetes

import (
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// metrics.k8s.io is an aggregated API in real Kubernetes (served by the
// metrics-server addon, not the core apiserver), so it doesn't fit the
// registry-backed resourceDef model: it has no persisted objects, only a
// point-in-time synthesis over live Pods and the synthetic Node. `kubectl
// top` is the primary consumer: without this endpoint it fails discovery
// before ever issuing a request.

const (
	apiGroupMetrics      = "metrics.k8s.io"
	apiVersionMetrics    = "v1beta1"
	metricsAPIVersion    = apiGroupMetrics + "/" + apiVersionMetrics
	metricsAPIPrefix     = "/apis/" + metricsAPIVersion
	metricsResourcePods  = "pods"
	metricsResourceNodes = "nodes"
	metricsWindow        = "60s"
	podMetricCPUUsage    = "250m"
	podMetricMemUsage    = "64Mi"
	nodeMetricCPUUsage   = "500m"
	nodeMetricMemUsage   = "128Mi"
)

// doMetrics answers the pods and nodes metrics kubectl top reads. Values are
// fixed synthetic constants: there is no real resource usage to sample in an
// in-memory emulator. The group-version's own APIResourceList is discovery.
func (s *ClusterState) doMetrics(req *Request) (*Result, error) {
	if !req.reads() {
		return nil, methodNotAllowed("k8s api: metrics.k8s.io: method not allowed: " + req.method())
	}

	if answer := s.metricsAnswer(req); answer != nil {
		return answer()
	}

	return nil, notFound("k8s api: metrics.k8s.io: unrecognized path " + metricsPath(req))
}

// metricsAnswer is the answer to a metrics path of a known shape: pods,
// nodes, nodes/{name}, namespaces/{ns}/pods and namespaces/{ns}/pods/{name}.
// It is nil for any other shape.
func (s *ClusterState) metricsAnswer(req *Request) func() (*Result, error) {
	if req.Subresource != "" {
		return nil
	}

	switch req.Resource {
	case metricsResourceNodes:
		if req.Namespace != "" {
			return nil
		}

		if req.Name == "" {
			return func() (*Result, error) { return s.nodeMetricsList(req) }
		}

		return func() (*Result, error) { return s.nodeMetricsItem(req.Name) }
	case metricsResourcePods:
		if req.Name == "" {
			return func() (*Result, error) { return s.podMetricsList(req, req.Namespace) }
		}

		if req.Namespace == "" {
			return nil
		}

		return func() (*Result, error) { return s.podMetricsItem(req.Namespace, req.Name) }
	default:
		return nil
	}
}

// metricsPath is the URL path of a metrics request, for the message naming it.
func metricsPath(req *Request) string {
	path := metricsAPIPrefix
	if req.Namespace != "" {
		path += "/" + namespacesSegment + "/" + req.Namespace
	}

	for _, seg := range []string{req.Resource, req.Name, req.Subresource} {
		if seg != "" {
			path += "/" + seg
		}
	}

	return path
}

// metricsAPIResourceList answers GET /apis/metrics.k8s.io/v1beta1: the
// group-version discovery document naming the two resources this endpoint
// serves.
func metricsAPIResourceList() map[string]any {
	return map[string]any{
		"kind":         "APIResourceList",
		"apiVersion":   "v1",
		"groupVersion": metricsAPIVersion,
		"resources": []map[string]any{
			{"name": metricsResourcePods, "namespaced": true, "kind": "PodMetrics", "verbs": []string{"get", "list"}},
			{"name": metricsResourceNodes, "namespaced": false, "kind": "NodeMetrics", "verbs": []string{"get", "list"}},
		},
	}
}

func (s *ClusterState) podMetricsList(req *Request, namespace string) (*Result, error) {
	sel, err := s.selectionFor(req.Options.LabelSelector, req.Options.FieldSelector, req.route())
	if err != nil {
		return nil, badRequest(err.Error())
	}

	s.mu.RLock()
	items := s.collectPodMetricsLocked(namespace, s.now(), sel)
	s.mu.RUnlock()

	return &Result{Object: map[string]any{
		"apiVersion": metricsAPIVersion,
		"kind":       "PodMetricsList",
		"items":      items,
	}}, nil
}

func (s *ClusterState) podMetricsItem(namespace, name string) (*Result, error) {
	s.mu.RLock()
	pod, ok := s.pods[podKey(namespace, name)]

	var obj map[string]any
	if ok {
		obj = podMetricsObject(pod, s.now())
	}
	s.mu.RUnlock()

	if !ok {
		return nil, notFound("k8s api: pod not found: " + namespace + "/" + name)
	}

	return &Result{Object: obj}, nil
}

// collectPodMetricsLocked returns PodMetrics for every live Pod in namespace
// ("" = all namespaces), sorted by "<namespace>/<name>" for a stable list
// order. Callers hold s.mu (at least RLock).
func (s *ClusterState) collectPodMetricsLocked(namespace string, now metav1.Time, sel selection) []map[string]any {
	keys := make([]string, 0, len(s.pods))

	for k, pod := range s.pods {
		if (namespace == "" || pod.Namespace == namespace) && sel.matches(pod) {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, podMetricsObject(s.pods[k], now))
	}

	return out
}

// podMetricsObject synthesizes a PodMetrics object with one fixed-usage entry
// per container in pod.
func podMetricsObject(pod *corev1.Pod, now metav1.Time) map[string]any {
	containers := make([]map[string]any, 0, len(pod.Spec.Containers))

	for i := range pod.Spec.Containers {
		c := &pod.Spec.Containers[i]
		containers = append(containers, map[string]any{
			"name":  c.Name,
			"usage": map[string]any{"cpu": podMetricCPUUsage, "memory": podMetricMemUsage},
		})
	}

	return map[string]any{
		"apiVersion": metricsAPIVersion,
		"kind":       "PodMetrics",
		"metadata":   map[string]any{"name": pod.Name, "namespace": pod.Namespace},
		"timestamp":  now,
		"window":     metricsWindow,
		"containers": containers,
	}
}

func (s *ClusterState) nodeMetricsList(req *Request) (*Result, error) {
	sel, err := s.selectionFor(req.Options.LabelSelector, req.Options.FieldSelector, req.route())
	if err != nil {
		return nil, badRequest(err.Error())
	}

	s.mu.RLock()
	now := s.now()

	nodes := s.nodesLocked()
	items := make([]map[string]any, 0, len(nodes))

	for i := range nodes {
		if sel.matches(&metav1.ObjectMeta{Name: nodes[i].name, Labels: nodes[i].labels}) {
			items = append(items, nodeMetricsObject(nodes[i].name, now))
		}
	}
	s.mu.RUnlock()

	return &Result{Object: map[string]any{
		"apiVersion": metricsAPIVersion,
		"kind":       "NodeMetricsList",
		"items":      items,
	}}, nil
}

func (s *ClusterState) nodeMetricsItem(name string) (*Result, error) {
	s.mu.RLock()
	now := s.now()

	nodes := s.nodesLocked()
	found := false

	for i := range nodes {
		if nodes[i].name == name {
			found = true

			break
		}
	}
	s.mu.RUnlock()

	if !found {
		return nil, notFound("k8s api: node not found: " + name)
	}

	return &Result{Object: nodeMetricsObject(name, now)}, nil
}

// nodeMetricsObject synthesizes fixed usage for one synthetic Node.
func nodeMetricsObject(name string, now metav1.Time) map[string]any {
	return map[string]any{
		"apiVersion": metricsAPIVersion,
		"kind":       "NodeMetrics",
		"metadata":   map[string]any{"name": name},
		"timestamp":  now,
		"window":     metricsWindow,
		"usage":      map[string]any{"cpu": nodeMetricCPUUsage, "memory": nodeMetricMemUsage},
	}
}
