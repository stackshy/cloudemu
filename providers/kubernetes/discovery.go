package kubernetes

import (
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
)

// Discovery is what a cluster serves: its version and every API group with the
// resources of each version. It is derived from what the engine actually
// dispatches, so discovery can never promise a resource the emulator does not
// serve. A tool that trusts discovery and then gets a 404 is worse off than one
// that cannot start.
type Discovery struct {
	Version version.Info
	// Groups lists the core API (the empty name) first.
	Groups []APIGroup
}

// APIGroup is an API group with every version it is served at, in Kubernetes
// priority order: the first is the preferred version.
type APIGroup struct {
	Name     string
	Versions []APIVersion
}

// APIVersion is one version of a group and the resources served at it.
type APIVersion struct {
	Version   string
	Resources []APIResource
}

// APIResource is one served resource or subresource ("deployments/scale").
type APIResource struct {
	Name       string
	Singular   string
	Kind       string
	Namespaced bool
	Verbs      []string
	Short      []string
}

// discovery reads the live registry, so a CRD created at runtime surfaces its
// group and resources immediately.
func (s *ClusterState) discovery() Discovery {
	defs := s.reg.allDefs()
	groups := discoveryGroupsFrom(defs)

	out := Discovery{Version: s.ServerVersion(), Groups: make([]APIGroup, 0, len(groups)+1)}
	out.Groups = append(out.Groups, APIGroup{
		Versions: []APIVersion{{Version: apiVersionV1, Resources: coreResourcesFrom(defs)}},
	})

	for _, gv := range groups {
		group := APIGroup{Name: gv.group, Versions: make([]APIVersion, 0, len(gv.versions))}
		for _, v := range gv.versions {
			group.Versions = append(group.Versions, APIVersion{Version: v, Resources: groupResourcesFrom(defs, gv.group, v)})
		}

		out.Groups = append(out.Groups, group)
	}

	return out
}

// groupResourcesFrom lists the resources of a version of a named group.
func groupResourcesFrom(defs []*resourceDef, group, ver string) []APIResource {
	switch (schema.GroupVersion{Group: group, Version: ver}) {
	case schema.GroupVersion{Group: apiGroupMetrics, Version: apiVersionMetrics}:
		return metricsResources()
	case schema.GroupVersion{Group: apiGroupAuthorization, Version: apiVersionV1}:
		return authorizationResources()
	default:
		return builtinResourcesFrom(defs, group, ver)
	}
}

// builtinResourcesFrom lists the stored resources of a group-version.
func builtinResourcesFrom(defs []*resourceDef, group, ver string) []APIResource {
	switch (schema.GroupVersion{Group: group, Version: ver}) {
	case schema.GroupVersion{Version: apiVersionV1}:
		return coreResourcesFrom(defs)
	case schema.GroupVersion{Group: apiGroupApps, Version: apiVersionV1}:
		return appsResourcesFrom(defs)
	case schema.GroupVersion{Group: apiGroupPolicy, Version: apiVersionV1}:
		return policyResources()
	default:
		return registryAPIResourcesFrom(defs, group, ver)
	}
}

// groupVersion pairs an API group with every version this server serves it at,
// in Kubernetes priority order: the first is the preferred version.
type groupVersion struct {
	group    string
	versions []string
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
func ServedKinds(group, ver string) []string {
	res := builtinResourcesFrom(registeredResources(), group, ver)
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

func coreResourcesFrom(defs []*resourceDef) []APIResource {
	reg := registryAPIResourcesFrom(defs, "", "v1")

	const typedCoreKinds = 8

	res := make([]APIResource, 0, typedCoreKinds+len(reg))
	res = append(res,
		APIResource{namespacesSegment, singularNamespace, kindNamespace, false, namespaceVerbs(), []string{"ns"}},
		APIResource{resourceConfigMaps, "configmap", kindConfigMap, true, rwVerbs(), []string{"cm"}},
		APIResource{resourcePods, "pod", kindPod, true, rwVerbs(), []string{"po"}},
		APIResource{resourcePodsEviction, "", "Eviction", true, []string{verbCreate}, nil},
		APIResource{resourceSecrets, "secret", kindSecret, true, rwVerbs(), nil},
		APIResource{resourceServiceAccounts, "serviceaccount", kindServiceAccount, true, rwVerbs(), []string{"sa"}},
		APIResource{resourceServices, "service", kindService, true, rwVerbs(), []string{"svc"}},
		// Endpoints are managed by the emulator (auto-created per Service and torn
		// down with it), so only the read verbs doEndpoints implements are
		// advertised: promising create/update/delete would have kubectl and
		// client-go issue writes that 405.
		APIResource{resourceEndpoints, "endpoints", kindEndpoints, true, []string{VerbGet, VerbList, VerbWatch}, []string{"ep"}},
	)

	return append(res, reg...)
}

// registryAPIResourcesFrom expands the registry-backed kinds of a group/version
// into discovery entries (the resource plus its /status and /scale
// subresources), so discovery is derived from the registry and can't drift
// from what the server actually serves.
func registryAPIResourcesFrom(defs []*resourceDef, group, ver string) []APIResource {
	out := make([]APIResource, 0, len(defs))

	for _, d := range defs {
		if d.group != group || d.version != ver {
			continue
		}

		out = append(out, APIResource{d.plural, strings.ToLower(d.kind), d.kind, d.namespaced, rwVerbs(), registryShortNames[d.plural]})

		if d.hasStatus {
			out = append(out, APIResource{
				d.plural + "/status", "", d.kind, d.namespaced, subresourceVerbs(), nil,
			})
		}

		if d.hasScale {
			out = append(out, APIResource{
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

func policyResources() []APIResource {
	// Only the verbs pdb.go implements. Advertising watch would have client-go
	// reflectors open a watch that returns a list and never streams, and
	// advertising patch would have kubectl and helm send a PATCH that 405s;
	// both failures land in the caller, far from the discovery document that
	// promised them.
	return []APIResource{
		{resourcePDBs, pdbSingular, kindPDB, true,
			strings.Fields("get list create update delete deletecollection"), []string{"pdb"}},
	}
}

func appsResourcesFrom(defs []*resourceDef) []APIResource {
	reg := registryAPIResourcesFrom(defs, apiGroupApps, "v1")

	const typedAppsEntries = 3

	res := make([]APIResource, 0, typedAppsEntries+len(reg))
	res = append(res,
		APIResource{resourceDeployments, "deployment", hpaTargetKindDeployment, true, rwVerbs(), []string{"deploy"}},
		APIResource{"deployments/status", "", hpaTargetKindDeployment, true, subresourceVerbs(), nil},
		APIResource{"deployments/scale", "", "Scale", true, subresourceVerbs(), nil},
	)

	return append(res, reg...)
}
