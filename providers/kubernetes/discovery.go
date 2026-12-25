package kubernetes

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// serveDiscovery answers the Kubernetes API discovery endpoints.
//
// Without these the emulator is usable only by code that hits a resource path
// directly (e.g. client-go's typed clients). Every tool that NEGOTIATES first
// (kubectl and helm both do) fails at startup with:
//
//	couldn't get current server API group list: the server could not find the
//	requested resource
//
// so it never reaches the resources that are implemented. Discovery is
// therefore not a nicety: it is what makes the working data plane reachable by
// real tooling.
//
// The advertised set is deliberately derived from what the engine
// actually dispatches, so discovery can never promise a resource the emulator
// does not serve. A tool that trusts discovery and then 404s is worse than one
// that cannot start.
//
// Returns false when the path is not a discovery request, so the caller falls
// through to normal resource routing.
func (s *ClusterState) serveDiscovery(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}

	switch strings.TrimSuffix(r.URL.Path, "/") {
	case "/api":
		k8sstatus.WriteJSON(w, http.StatusOK, map[string]any{
			"kind":       "APIVersions",
			"apiVersion": "v1",
			"versions":   []string{"v1"},
			"serverAddressByClientCIDRs": []map[string]string{
				{"clientCIDR": "0.0.0.0/0", "serverAddress": r.Host},
			},
		})

		return true

	case "/apis":
		groups := make([]map[string]any, 0)
		for _, gv := range s.discoveryGroups() {
			groups = append(groups, apiGroup(gv.group, gv.versions))
		}

		k8sstatus.WriteJSON(w, http.StatusOK, map[string]any{
			"kind":       "APIGroupList",
			"apiVersion": "v1",
			"groups":     groups,
		})

		return true

	case "/api/v1":
		k8sstatus.WriteJSON(w, http.StatusOK, apiResourceList("", "v1", s.coreResources()))

		return true

	// OpenAPI (v2 JSON/protobuf and v3) is served cluster-independently by
	// server/kubernetes before the request reaches this handler, from
	// ServedGroupVersions and ServedKinds. Helm and kubectl both validate
	// rendered manifests against it.

	// /version is not discovery proper, but kubectl and helm both probe it and
	// some code paths refuse to proceed without a parseable server version.
	case "/version":
		// The body is per cluster: EKS, AKS and GKE each format it their own way.
		k8sstatus.WriteJSON(w, http.StatusOK, s.ServerVersion())

		return true
	}

	// Group-version discovery: /apis/<group>/<version>. Derived from the
	// registry (plus the typed apps/policy groups) so every served group and
	// its resources, including subresources, are advertised.
	if res, gv, group, ok := s.groupVersionDiscovery(r.URL.Path); ok {
		k8sstatus.WriteJSON(w, http.StatusOK, apiResourceList(group, gv, res))

		return true
	}

	return false
}

// serveMetricsPath answers a metrics.k8s.io path that names no resource: the
// group-version's own APIResourceList, or a 404 for a path of no known shape.
func (*ClusterState) serveMetricsPath(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		k8sstatus.WriteMethodNotAllowed(w, "k8s api: metrics.k8s.io: method not allowed: "+r.Method)

		return
	}

	if len(splitPath(strings.TrimPrefix(r.URL.Path, metricsAPIPrefix))) == 0 {
		k8sstatus.WriteJSON(w, http.StatusOK, metricsAPIResourceList())

		return
	}

	k8sstatus.WriteNotFound(w, "k8s api: metrics.k8s.io: unrecognized path "+r.URL.Path)
}

// groupVersion pairs an API group with every version this server serves it at,
// in Kubernetes priority order: the first is the preferred version.
type groupVersion struct {
	group    string
	versions []string
}

// discoveryGroups (method) advertises groups from the LIVE registry, so a CRD
// created at runtime surfaces its group in discovery immediately.
func (s *ClusterState) discoveryGroups() []groupVersion {
	return discoveryGroupsFrom(s.reg.allDefs())
}

// discoveryGroupsFrom lists the non-core API groups the server serves with all
// their versions, built from the typed handlers (apps, policy), the aggregated
// metrics.k8s.io and authorization.k8s.io APIs, plus the supplied defs so new
// groups surface automatically. A group served at several versions (OpenShift's
// machine.openshift.io has v1 and v1beta1) lists each of them: client-go reads
// /apis/<group>/<version> only for the versions listed here.
func discoveryGroupsFrom(defs []*resourceDef) []groupVersion {
	out := []groupVersion{
		{"apps", []string{"v1"}}, {"policy", []string{"v1"}},
		{apiGroupMetrics, []string{apiVersionMetrics}}, {apiGroupAuthorization, []string{apiVersionV1}},
	}

	index := map[string]int{}
	for i, gv := range out {
		index[gv.group] = i
	}

	fixed := len(out)

	for _, d := range defs {
		if d.group == "" {
			continue
		}

		i, ok := index[d.group]
		if !ok {
			index[d.group] = len(out)
			out = append(out, groupVersion{group: d.group, versions: []string{d.version}})

			continue
		}

		if i >= fixed && !slices.Contains(out[i].versions, d.version) {
			out[i].versions = append(out[i].versions, d.version)
		}
	}

	for i := fixed; i < len(out); i++ {
		slices.SortFunc(out[i].versions, compareKubeVersions)
	}

	return out
}

// GroupVersion is an API group and version the server serves. Group is empty
// for the core API.
type GroupVersion struct {
	Group, Version string
}

// ServedGroupVersions lists the built-in group-versions every cluster serves:
// the core v1 API first, then each /apis group at each of its versions. The
// OpenAPI documents are built from it.
func ServedGroupVersions() []GroupVersion {
	out := []GroupVersion{{Version: apiVersionV1}}

	for _, gv := range discoveryGroupsFrom(registeredResources()) {
		for _, v := range gv.versions {
			out = append(out, GroupVersion{Group: gv.group, Version: v})
		}
	}

	return out
}

// ServedKinds returns the distinct kinds the server serves in a group-version,
// reusing the same source discovery is built from so the two can't drift.
func ServedKinds(group, version string) []string {
	var res []apiResource

	defs := registeredResources()

	switch {
	case group == "" && version == apiVersionV1:
		res = coreResourcesFrom(defs)
	case group == apiGroupApps && version == apiVersionV1:
		res = appsResourcesFrom(defs)
	case group == apiGroupPolicy && version == apiVersionV1:
		res = policyResources()
	default:
		res = registryAPIResourcesFrom(defs, group, version)
	}

	seen := map[string]bool{}
	kinds := make([]string, 0, len(res))

	for _, r := range res {
		// Skip subresources (name contains '/', e.g. deployments/scale): they
		// share their parent's Kind and aren't separately validated.
		if strings.Contains(r.Name, "/") || seen[r.Kind] {
			continue
		}

		seen[r.Kind] = true

		kinds = append(kinds, r.Kind)
	}

	return kinds
}

// compareKubeVersions orders API versions by Kubernetes priority, highest
// first: GA before beta before alpha, then the higher major, then the higher
// pre-release number (v2 > v1 > v1beta2 > v1beta1 > v1alpha1). Versions that do
// not look like Kubernetes versions sort last, by name. This is the order the
// API server uses to pick a group's preferred version.
func compareKubeVersions(a, b string) int {
	ka, oka := parseKubeVersion(a)
	kb, okb := parseKubeVersion(b)

	switch {
	case oka != okb:
		if oka {
			return -1
		}

		return 1
	case !oka:
		return strings.Compare(a, b)
	case ka.level != kb.level:
		return kb.level - ka.level
	case ka.major != kb.major:
		return kb.major - ka.major
	default:
		return kb.minor - ka.minor
	}
}

// Stability levels of a Kubernetes API version, highest first.
const (
	levelGA    = 2
	levelBeta  = 1
	levelAlpha = 0
)

// kubeVersion is a parsed vN, vNbetaM or vNalphaM; level is levelGA,
// levelBeta or levelAlpha.
type kubeVersion struct {
	level, major, minor int
}

func parseKubeVersion(v string) (kubeVersion, bool) {
	rest, ok := strings.CutPrefix(v, "v")
	if !ok {
		return kubeVersion{}, false
	}

	level, pre := levelGA, ""

	for _, stage := range []struct {
		name  string
		level int
	}{{"beta", levelBeta}, {"alpha", levelAlpha}} {
		if before, after, found := strings.Cut(rest, stage.name); found {
			rest, pre, level = before, after, stage.level

			break
		}
	}

	major, err := strconv.Atoi(rest)
	if err != nil || major <= 0 {
		return kubeVersion{}, false
	}

	minor := 0

	if level < levelGA {
		if minor, err = strconv.Atoi(pre); err != nil || minor <= 0 {
			return kubeVersion{}, false
		}
	}

	return kubeVersion{level: level, major: major, minor: minor}, true
}

// groupVersionDiscovery returns the resource list for a /apis/<group>/<version>
// path, or ok=false if the path isn't a served group-version. Reads the live
// registry so CRD group-versions resolve.
func (s *ClusterState) groupVersionDiscovery(path string) (res []apiResource, groupVersionStr, group string, ok bool) {
	parts := splitPath(strings.TrimSuffix(path, "/"))
	if len(parts) != 3 || parts[0] != pathSegAPIs {
		return nil, "", "", false
	}

	group, version := parts[1], parts[2]

	switch {
	case group == apiGroupApps && version == apiVersionV1:
		return s.appsResources(), "apps/v1", apiGroupApps, true
	case group == apiGroupPolicy && version == apiVersionV1:
		return policyResources(), "policy/v1", apiGroupPolicy, true
	case group == apiGroupAuthorization && version == apiVersionV1:
		return authorizationResources(), apiGroupAuthorization + "/v1", apiGroupAuthorization, true
	default:
		r := registryAPIResourcesFrom(s.reg.allDefs(), group, version)
		if len(r) == 0 {
			return nil, "", "", false
		}

		return r, group + "/" + version, group, true
	}
}

func apiGroup(name string, versions []string) map[string]any {
	list := make([]map[string]string, 0, len(versions))
	for _, v := range versions {
		list = append(list, map[string]string{"groupVersion": name + "/" + v, "version": v})
	}

	return map[string]any{
		"name":             name,
		"versions":         list,
		"preferredVersion": list[0],
	}
}

func apiResourceList(group, groupVersion string, res []apiResource) map[string]any {
	out := make([]map[string]any, 0, len(res))

	for _, x := range res {
		entry := map[string]any{
			"name":         x.Name,
			"singularName": x.Singular,
			"namespaced":   x.Namespaced,
			"kind":         x.Kind,
			"group":        group,
			"verbs":        x.Verbs,
		}
		// shortNames is what makes `kubectl get ns` / `get deploy` resolve;
		// without it kubectl reports "the server doesn't have a resource type",
		// which reads like the resource is missing rather than un-aliased.
		if len(x.Short) > 0 {
			entry["shortNames"] = x.Short
		}

		// kubectl drain evicts only when the entry names the Eviction's group and
		// version; without it, it deletes.
		if x.Name == resourcePodsEviction {
			entry["group"], entry["version"] = apiGroupPolicy, apiVersionV1
		}

		out = append(out, entry)
	}

	return map[string]any{
		"kind":         "APIResourceList",
		"apiVersion":   "v1",
		"groupVersion": groupVersion,
		"resources":    out,
	}
}

type apiResource struct {
	Name       string
	Singular   string
	Kind       string
	Namespaced bool
	Verbs      []string
	Short      []string
}

const (
	resourcePodsEviction = "pods/" + subresourceEviction
	verbCreate           = "create"
)

// rwVerbs is what the implemented handlers actually support. Advertising
// anything beyond this would have tooling attempt calls that 405.
func rwVerbs() []string {
	return append(namespaceVerbs(), "deletecollection")
}

// Kind names repeated across the discovery lists.
const (
	kindNamespace     = "Namespace"
	singularNamespace = "namespace"
)

// namespaceVerbs is rwVerbs without deletecollection, which namespaces lack.
func namespaceVerbs() []string {
	return strings.Fields("get list watch create update patch delete")
}

// coreResources (method) reads the live registry so CRD core-group kinds (rare,
// but allowed) surface. coreResourcesFrom is the pure form ServedKinds uses.
func (s *ClusterState) coreResources() []apiResource {
	return coreResourcesFrom(s.reg.allDefs())
}

func coreResourcesFrom(defs []*resourceDef) []apiResource {
	reg := registryAPIResourcesFrom(defs, "", "v1")

	const typedCoreKinds = 8

	res := make([]apiResource, 0, typedCoreKinds+len(reg))
	res = append(res,
		apiResource{namespacesSegment, singularNamespace, kindNamespace, false, namespaceVerbs(), []string{"ns"}},
		apiResource{"configmaps", "configmap", "ConfigMap", true, rwVerbs(), []string{"cm"}},
		apiResource{"pods", "pod", "Pod", true, rwVerbs(), []string{"po"}},
		apiResource{resourcePodsEviction, "", "Eviction", true, []string{verbCreate}, nil},
		apiResource{"secrets", "secret", "Secret", true, rwVerbs(), nil},
		apiResource{"serviceaccounts", "serviceaccount", "ServiceAccount", true, rwVerbs(), []string{"sa"}},
		apiResource{"services", "service", "Service", true, rwVerbs(), []string{"svc"}},
		// Endpoints are managed by the emulator (auto-created per Service and torn
		// down with it), so only the read verbs doEndpoints implements are
		// advertised: promising create/update/delete would have kubectl and
		// client-go issue writes that 405.
		apiResource{"endpoints", "endpoints", "Endpoints", true, []string{"get", "list", "watch"}, []string{"ep"}},
	)

	return append(res, reg...)
}

// registryAPIResources expands the registry-backed kinds of a group/version
// into discovery entries (the resource plus its /status and /scale
// subresources), so discovery is derived from the registry and can't drift
// from what the server actually serves.
func registryAPIResourcesFrom(defs []*resourceDef, group, version string) []apiResource {
	out := make([]apiResource, 0, len(defs))

	for _, d := range defs {
		if d.group != group || d.version != version {
			continue
		}

		out = append(out, apiResource{d.plural, strings.ToLower(d.kind), d.kind, d.namespaced, rwVerbs(), registryShortNames[d.plural]})

		if d.hasStatus {
			out = append(out, apiResource{
				d.plural + "/status", "", d.kind, d.namespaced, subresourceVerbs(), nil,
			})
		}

		if d.hasScale {
			out = append(out, apiResource{
				d.plural + "/scale", "", "Scale", d.namespaced, subresourceVerbs(), nil,
			})
		}
	}

	return out
}

func subresourceVerbs() []string { return []string{"get", "patch", "update"} }

// registryShortNames maps a registry resource's plural to the kubectl short
// names real clusters advertise, so `kubectl get pvc/hpa/sts/...` resolves.
//
//nolint:gochecknoglobals // immutable package-level lookup table.
var registryShortNames = map[string][]string{
	"persistentvolumeclaims":    {"pvc"},
	"persistentvolumes":         {"pv"},
	"horizontalpodautoscalers":  {"hpa"},
	"statefulsets":              {"sts"},
	"replicasets":               {"rs"},
	"daemonsets":                {"ds"},
	"cronjobs":                  {"cj"},
	"ingresses":                 {"ing"},
	"networkpolicies":           {"netpol"},
	"storageclasses":            {"sc"},
	"resourcequotas":            {"quota"},
	"limitranges":               {"limits"},
	"events":                    {"ev"},
	"nodes":                     {"no"},
	"customresourcedefinitions": {"crd", "crds"},
	// OpenShift (*.openshift.io) short names — only surface on OpenShift-flavored
	// clusters, where these plurals are registered. `oc get dc/is/bc/scc/...`.
	"deploymentconfigs":          {"dc"},
	"imagestreams":               {"is"},
	"buildconfigs":               {"bc"},
	"securitycontextconstraints": {"scc"},
	"clusterresourcequotas":      {"clusterquota", "crq"},
}

func policyResources() []apiResource {
	// Only the verbs pdb.go implements. Advertising watch would have client-go
	// reflectors open a watch that returns a list and never streams, and
	// advertising patch would have kubectl and helm send a PATCH that 405s;
	// both failures land in the caller, far from the discovery document that
	// promised them.
	return []apiResource{
		{resourcePDBs, pdbSingular, kindPDB, true,
			strings.Fields("get list create update delete deletecollection"), []string{"pdb"}},
	}
}

// appsResources (method) reads the live registry. appsResourcesFrom is the pure
// form OpenAPI uses.
func (s *ClusterState) appsResources() []apiResource {
	return appsResourcesFrom(s.reg.allDefs())
}

func appsResourcesFrom(defs []*resourceDef) []apiResource {
	reg := registryAPIResourcesFrom(defs, apiGroupApps, "v1")

	const typedAppsEntries = 3

	res := make([]apiResource, 0, typedAppsEntries+len(reg))
	res = append(res,
		apiResource{"deployments", "deployment", "Deployment", true, rwVerbs(), []string{"deploy"}},
		apiResource{"deployments/status", "", "Deployment", true, subresourceVerbs(), nil},
		apiResource{"deployments/scale", "", "Scale", true, subresourceVerbs(), nil},
	)

	return append(res, reg...)
}
