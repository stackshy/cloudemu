package kubernetes

import (
	"io"
	"net/http"
	"strings"

	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// metrics.k8s.io is an aggregated API: metrics-server answers its own
// discovery document, with fewer fields than the apiserver's.
const (
	apiGroupMetrics  = "metrics.k8s.io"
	metricsAPIPrefix = "/apis/" + apiGroupMetrics + "/v1beta1"
)

// versionPath is not discovery proper, but kubectl and helm probe it, and EKS,
// AKS and GKE each format it their own way.
const versionPath = "/version"

// coreVersion is the version of the core API and of the discovery documents.
const coreVersion = "v1"

// apiVersions is the /api document.
type apiVersions struct {
	APIVersion string              `json:"apiVersion"`
	Kind       string              `json:"kind"`
	Addresses  []map[string]string `json:"serverAddressByClientCIDRs"`
	Versions   []string            `json:"versions"`
}

// apiGroupList is the /apis document.
type apiGroupList struct {
	APIVersion string     `json:"apiVersion"`
	Groups     []apiGroup `json:"groups"`
	Kind       string     `json:"kind"`
}

type apiGroup struct {
	Name             string         `json:"name"`
	PreferredVersion groupVersion   `json:"preferredVersion"`
	Versions         []groupVersion `json:"versions"`
}

type groupVersion struct {
	GroupVersion string `json:"groupVersion"`
	Version      string `json:"version"`
}

// apiResourceList is the document of one group-version.
type apiResourceList[T any] struct {
	APIVersion   string `json:"apiVersion"`
	GroupVersion string `json:"groupVersion"`
	Kind         string `json:"kind"`
	Resources    []T    `json:"resources"`
}

// apiResource is one resource of a group-version. Version is set, and Group
// names another group, only where the resource's kind is not of the
// group-version it is listed under.
type apiResource struct {
	Categories   []string `json:"categories,omitempty"`
	Group        string   `json:"group"`
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Namespaced   bool     `json:"namespaced"`
	ShortNames   []string `json:"shortNames,omitempty"`
	SingularName string   `json:"singularName"`
	Verbs        []string `json:"verbs"`
	Version      string   `json:"version,omitempty"`
}

// metricsResource is what metrics-server says of a resource.
type metricsResource struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Namespaced bool     `json:"namespaced"`
	Verbs      []string `json:"verbs"`
}

// serveNonResource answers a path that names no resource: the discovery
// documents, /version, or a 404. kubectl and helm negotiate through these
// before they touch a resource.
func (h *Handler) serveNonResource(w http.ResponseWriter, r *http.Request, uid string) {
	metrics := strings.HasPrefix(r.URL.Path, metricsAPIPrefix)

	if r.Method != http.MethodGet {
		if metrics {
			k8sstatus.WriteMethodNotAllowed(w, "metrics.k8s.io: method not allowed: "+r.Method)
		} else {
			k8sstatus.WriteNotFound(w, "unrecognized path "+r.URL.Path)
		}

		return
	}

	d, err := h.api.Discovery(r.Context(), uid)
	if err != nil {
		k8sstatus.WriteError(w, err)

		return
	}

	doc := discoveryDocument(r, &d)

	switch {
	case doc != nil:
		k8sstatus.WriteJSON(w, http.StatusOK, doc)
	case metrics:
		k8sstatus.WriteNotFound(w, "metrics.k8s.io: unrecognized path "+r.URL.Path)
	default:
		k8sstatus.WriteNotFound(w, "unrecognized path "+r.URL.Path)
	}
}

// discoveryDocument is the document at the request's path, or nil for none.
func discoveryDocument(r *http.Request, d *k8s.Discovery) any {
	switch strings.TrimSuffix(r.URL.Path, "/") {
	case "/api":
		return apiVersions{
			APIVersion: coreVersion,
			Kind:       "APIVersions",
			Addresses:  []map[string]string{{"clientCIDR": "0.0.0.0/0", "serverAddress": r.Host}},
			Versions:   []string{coreVersion},
		}
	case "/apis":
		return groupListDocument(d)
	case versionPath:
		return d.Version
	}

	group, version, ok := groupVersionPath(r.URL.Path)
	if !ok {
		return nil
	}

	resources := servedResources(d, group, version)
	if len(resources) == 0 {
		return nil
	}

	if group == apiGroupMetrics {
		return metricsListDocument(version, resources)
	}

	return resourceListDocument(group, version, resources)
}

// groupVersionPath splits /api/<version> (the core group) and
// /apis/<group>/<version>.
func groupVersionPath(path string) (group, version string, ok bool) {
	parts := splitPath(path)

	switch {
	case len(parts) == 2 && parts[0] == pathSegAPI:
		return "", parts[1], true
	case len(parts) == 3 && parts[0] == pathSegAPIs:
		return parts[1], parts[2], true
	default:
		return "", "", false
	}
}

// servedResources lists the resources of a group-version, none when it is not
// served.
func servedResources(d *k8s.Discovery, group, version string) []k8s.APIResource {
	for _, g := range d.Groups {
		if g.Name != group {
			continue
		}

		for _, v := range g.Versions {
			if v.Version == version {
				return v.Resources
			}
		}
	}

	return nil
}

// groupListDocument is the /apis document: every group but the core one.
func groupListDocument(d *k8s.Discovery) apiGroupList {
	groups := make([]apiGroup, 0, len(d.Groups))

	for _, g := range d.Groups {
		if g.Name == "" {
			continue
		}

		versions := make([]groupVersion, 0, len(g.Versions))
		for _, v := range g.Versions {
			versions = append(versions, groupVersion{GroupVersion: g.Name + "/" + v.Version, Version: v.Version})
		}

		groups = append(groups, apiGroup{Name: g.Name, PreferredVersion: versions[0], Versions: versions})
	}

	return apiGroupList{APIVersion: coreVersion, Groups: groups, Kind: "APIGroupList"}
}

// resourceListDocument is the document of one group-version.
func resourceListDocument(group, version string, res []k8s.APIResource) apiResourceList[apiResource] {
	out := make([]apiResource, 0, len(res))

	for i := range res {
		x := &res[i]
		// Without ShortNames kubectl reports "the server doesn't have a resource
		// type" for `get ns` or `get deploy`, which reads like the resource is
		// missing rather than un-aliased.
		entry := apiResource{
			Categories: x.Categories, Group: group, Kind: x.Kind, Name: x.Name, Namespaced: x.Namespaced,
			ShortNames: x.Short, SingularName: x.Singular, Verbs: x.Verbs,
		}

		// kubectl drain evicts only when the entry names the Eviction's group and
		// version; without it, it deletes.
		if x.Name == "pods/"+subresourceEviction {
			entry.Group, entry.Version = policyv1.GroupName, policyv1.SchemeGroupVersion.Version
		}

		out = append(out, entry)
	}

	return newResourceList(group, version, out)
}

// metricsListDocument is metrics-server's document of metrics.k8s.io.
func metricsListDocument(version string, res []k8s.APIResource) apiResourceList[metricsResource] {
	out := make([]metricsResource, 0, len(res))
	for i := range res {
		out = append(out, metricsResource{
			Kind: res[i].Kind, Name: res[i].Name, Namespaced: res[i].Namespaced, Verbs: res[i].Verbs,
		})
	}

	return newResourceList(apiGroupMetrics, version, out)
}

func newResourceList[T any](group, version string, resources []T) apiResourceList[T] {
	return apiResourceList[T]{
		APIVersion:   coreVersion,
		GroupVersion: schema.GroupVersion{Group: group, Version: version}.String(),
		Kind:         "APIResourceList",
		Resources:    resources,
	}
}

// isHealthPath reports whether path (below the /k8s/<uid> prefix) is an
// apiserver health endpoint, which every client may read without credentials.
// Each endpoint also answers for one named check below it, such as
// /readyz/ping.
func isHealthPath(path string) bool {
	for _, base := range [...]string{"/healthz", "/livez", "/readyz"} {
		if path == base || strings.HasPrefix(path, base+"/") {
			return true
		}
	}

	return false
}

// serveHealth answers a GET or HEAD of a health endpoint with "ok", as a
// healthy apiserver does. It reports false for any other request.
func serveHealth(w http.ResponseWriter, r *http.Request) bool {
	if !isHealthPath(r.URL.Path) || !isRead(r.Method) {
		return false
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, "ok")
	}

	return true
}
