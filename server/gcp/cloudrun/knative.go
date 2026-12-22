package cloudrun

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
)

// This file routes the Cloud Run Admin API v1 (Knative style), which gcloud
// uses for services, revisions, routes, jobs, executions and tasks. The region
// comes from the regional host name (us-central1-run.googleapis.com); the
// namespace is the project.

const (
	servingPrefix    = "/apis/serving.knative.dev/v1/namespaces/"
	runPrefix        = "/apis/run.googleapis.com/v1/namespaces/"
	projectsV1Prefix = "/v1/projects/"
	servingVersion   = "serving.knative.dev/v1"
	runVersion       = "run.googleapis.com/v1"

	kindServices   = "services"
	kindRevisions  = "revisions"
	kindRoutes     = "routes"
	kindJobs       = "jobs"
	kindExecutions = "executions"
	kindTasks      = "tasks"

	allValue = "all" // dryRun=all and ingress "all"

	keyAPIVersion = "apiVersion"
	keyKind       = "kind"
	keyStatus     = "status"
)

var regionalHost = regexp.MustCompile(`^([a-z]+-[a-z]+\d+)-`)

// knRequest is one parsed v1 request.
type knRequest struct {
	project string
	kind    string
	name    string
	action  string
	region  string // "" when the host names none
}

func isKnativePath(path string) bool {
	return strings.HasPrefix(path, servingPrefix) || strings.HasPrefix(path, runPrefix)
}

func parseKnative(r *http.Request) (knRequest, bool) {
	prefix := servingPrefix
	if strings.HasPrefix(r.URL.Path, runPrefix) {
		prefix = runPrefix
	}

	parts := strings.Split(strings.TrimPrefix(r.URL.Path, prefix), "/")

	const minParts, maxParts = 2, 3
	if len(parts) < minParts || len(parts) > maxParts || parts[0] == "" {
		return knRequest{}, false
	}

	k := knRequest{project: parts[0], kind: parts[1], region: regionOfHost(r.Host)}
	if len(parts) == maxParts {
		k.name, k.action, _ = splitColon(parts[2])
	}

	serving := prefix == servingPrefix
	known := []string{kindJobs, kindExecutions, kindTasks}

	if serving {
		known = []string{kindServices, kindRevisions, kindRoutes}
	}

	return k, slices.Contains(known, k.kind)
}

func regionOfHost(host string) string {
	if m := regionalHost.FindStringSubmatch(host); m != nil {
		return m[1]
	}

	return ""
}

// path returns the v2-style address of a resource in location.
func (k *knRequest) path(location string) *crPath {
	if location == "" {
		location = k.region
	}

	return &crPath{project: k.project, location: location}
}

// visible reports whether a resource in location is served by this endpoint.
func (k *knRequest) visible(location string) bool {
	return k.region == "" || location == "" || location == k.region
}

func (h *Handler) serveKnative(w http.ResponseWriter, r *http.Request) {
	k, ok := parseKnative(r)
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported path")
		return
	}

	switch k.kind {
	case kindServices:
		h.knServices(w, r, &k)
	case kindRevisions:
		h.knRevisions(w, r, &k)
	case kindRoutes:
		h.knRoutes(w, r, &k)
	case kindJobs:
		h.knJobs(w, r, &k)
	case kindExecutions:
		h.knExecutions(w, r, &k)
	default:
		h.knTasks(w, r, &k)
	}
}

func knMethodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
}

func knDryRun(r *http.Request) bool { return r.URL.Query().Get("dryRun") == allValue }

// knStatus is the v1 delete response.
func knStatus() map[string]any {
	return map[string]any{keyAPIVersion: "v1", keyKind: "Status", keyStatus: "Success"}
}

// knListVisible converts the stored resources this endpoint serves and writes
// them as a v1 list.
func knListVisible[D, W any](w http.ResponseWriter, r *http.Request, k *knRequest, apiVersion, kind string,
	list func() ([]D, error), location func(*D) string, conv func(*D) W, meta func(*W) *knMeta,
) {
	items, err := list()
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]W, 0, len(items))

	for i := range items {
		if k.visible(location(&items[i])) {
			out = append(out, conv(&items[i]))
		}
	}

	knList(w, r, apiVersion, kind, out, meta)
}

// knList writes a v1 list, applying labelSelector, limit and continue.
func knList[T any](w http.ResponseWriter, r *http.Request, apiVersion, kind string, items []T, meta func(*T) *knMeta) {
	selector := r.URL.Query().Get("labelSelector")
	items = slices.DeleteFunc(items, func(it T) bool { return !matchesSelector(meta(&it).Labels, selector) })

	size, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	start, _ := strconv.Atoi(r.URL.Query().Get("continue"))
	start = min(max(start, 0), len(items))
	listMeta := map[string]any{}

	items = items[start:]
	if size > 0 && size < len(items) {
		items = items[:size]
		listMeta["continue"] = strconv.Itoa(start + size)
	}

	if items == nil {
		items = []T{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		keyAPIVersion: apiVersion, keyKind: kind + "List", "metadata": listMeta, "items": items,
	})
}

// matchesSelector evaluates the equality-based "k=v,k2!=v2" selector form.
func matchesSelector(labels map[string]string, selector string) bool {
	for _, term := range strings.Split(selector, ",") {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}

		if !matchesTerm(labels, term) {
			return false
		}
	}

	return true
}

// matchesTerm evaluates one selector term; gcloud writes "k = v" with spaces.
func matchesTerm(labels map[string]string, term string) bool {
	if k, v, ok := strings.Cut(term, "!="); ok {
		return labels[strings.TrimSpace(k)] != strings.TrimSpace(v)
	}

	k, v, ok := strings.Cut(term, "=")
	k = strings.TrimSpace(k)

	if !ok {
		_, present := labels[k]

		return present
	}

	return labels[k] == strings.TrimSpace(strings.TrimPrefix(v, "="))
}

// decodeKnative reads a v1 JSON body.
func decodeKnative(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON: "+err.Error())
		return false
	}

	return true
}

// matchesProjectsV1 claims the v1 project-scoped Cloud Run paths (locations,
// service list and IAM). Other services share these shapes, so a request hinted
// for Cloud Run is claimed; an unhinted one only when it is an IAM verb on a
// service or job this backend holds at exactly that project and location.
// Everything else falls through to the path's other owners.
func (h *Handler) matchesProjectsV1(r *http.Request) bool {
	p, ok := parseProjectsV1(r.URL.Path)
	if !ok {
		return false
	}

	if sharedpath.Is(r, sharedpath.CloudRun) || strings.Contains(r.UserAgent(), "gcloud.run.") {
		return true
	}

	if !gcpiam.IsVerb(p.action) || sharedpath.API(r) != "" {
		return false
	}

	return h.holds(r, &p)
}

// holds reports whether p names a Run resource. A service that Dataproc
// Metastore also holds stays with Metastore, the path's earlier owner.
func (h *Handler) holds(r *http.Request, p *crPath) bool {
	if p.kind == jobsSeg {
		j, err := h.cr.GetJob(r.Context(), p.name)

		return err == nil && sameScope(p, j.Project, j.Location, j.LocationDefaulted)
	}

	s, err := h.cr.GetService(r.Context(), p.name)
	if err != nil || !sameScope(p, s.Project, s.Location, s.LocationDefaulted) {
		return false
	}

	return h.iamRival == nil || !h.iamRival(r.Context(), p.project, p.location, p.name)
}

// sameScope compares a path's scope with a resource's. A resource created
// through the library may carry no project. A v1 create with no regional host
// or location label (Terraform behind an endpoint override) names no region, so
// such a resource matches any location.
func sameScope(p *crPath, project, location string, defaulted bool) bool {
	return (project == "" || project == p.project) && (defaulted || location == p.location)
}

// parseProjectsV1 parses /v1/projects/{p}/locations[/{l}/{services|jobs}[/{name}[:verb]]].
func parseProjectsV1(path string) (crPath, bool) {
	rest, ok := strings.CutPrefix(path, projectsV1Prefix)
	if !ok {
		return crPath{}, false
	}

	parts := strings.Split(rest, "/")

	const listLocations, collection, item = 2, 4, 5
	if len(parts) < listLocations || parts[1] != locationsSeg {
		return crPath{}, false
	}

	p := crPath{project: parts[0]}
	if len(parts) == listLocations {
		return p, true
	}

	if len(parts) < collection || len(parts) > item {
		return crPath{}, false
	}

	p.location, p.kind = parts[2], parts[3]
	if len(parts) == item {
		p.name, p.action, _ = splitColon(parts[4])
		if p.action == "" {
			return crPath{}, false
		}
	}

	owned := ownsProjectsV1(&p)

	return p, owned
}

// ownsProjectsV1 limits the claimed shapes to service lists and IAM verbs.
func ownsProjectsV1(p *crPath) bool {
	return p.kind == servicesSeg || (p.kind == jobsSeg && p.action != "")
}

func runRegions() []string {
	return []string{
		"asia-east1", "asia-northeast1", "asia-south1", "asia-southeast1", "australia-southeast1",
		"europe-north1", "europe-west1", "europe-west2", "europe-west3", "europe-west4",
		"northamerica-northeast1", "southamerica-east1", "us-central1", "us-east1", "us-east4", "us-west1",
	}
}

func (h *Handler) serveProjectsV1(w http.ResponseWriter, r *http.Request) {
	p, ok := parseProjectsV1(r.URL.Path)

	switch {
	case !ok:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported path")
	case p.location == "":
		out := make([]map[string]any, 0, len(runRegions()))
		for _, region := range runRegions() {
			out = append(out, map[string]any{"name": "projects/" + p.project + "/locations/" + region, "locationId": region})
		}

		writeJSON(w, http.StatusOK, map[string]any{"locations": out})
	case p.action != "" && p.kind == servicesSeg:
		h.serveIam(w, r, &p, p.serviceName(p.name), h.serviceExists)
	case p.action != "":
		h.serveIam(w, r, &p, p.jobName(p.name), h.jobExists)
	case r.Method == http.MethodGet:
		k := knRequest{project: p.project, region: strings.TrimSuffix(p.location, "-")}
		h.knListServices(w, r, &k)
	default:
		knMethodNotAllowed(w)
	}
}
