package cloudrun

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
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
		var ok bool
		if k.name, k.action, ok = splitVerb(parts[2]); !ok || !hasVerb(k.kind, k.action) {
			return knRequest{}, false
		}
	}

	serving := prefix == servingPrefix
	known := []string{kindJobs, kindExecutions, kindTasks}

	if serving {
		known = []string{kindServices, kindRevisions, kindRoutes}
	}

	return k, slices.Contains(known, k.kind)
}

// hasVerb reports whether resources of kind have the custom method verb. Every
// kind has "", the plain resource path.
func hasVerb(kind, verb string) bool {
	switch verb {
	case "":
		return true
	case actionRun:
		return kind == kindJobs
	case actionCancel:
		return kind == kindExecutions
	default:
		return false
	}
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

// visible reports whether a resource of project in location is served by this
// endpoint.
func (k *knRequest) visible(project, location string) bool {
	return project == k.project && (k.region == "" || location == k.region)
}

// lookup returns the context and name that find a resource by id: its full name
// on a regional endpoint, else its bare id within the project.
func (k *knRequest) lookup(r *http.Request, kind, id string) (ctx context.Context, name string) {
	if k.region == "" {
		return projectctx.WithProject(r.Context(), k.project), id
	}

	return r.Context(), "projects/" + k.project + "/locations/" + k.region + "/" + kind + "/" + id
}

func (h *Handler) serveKnative(w http.ResponseWriter, r *http.Request) {
	k, ok := parseKnative(r)
	if !ok {
		writeNoMethod(w, r)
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
	list func() ([]D, error), scope func(*D) (project, location string), conv func(*D) W, meta func(*W) *knMeta,
) {
	items, err := list()
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]W, 0, len(items))

	for i := range items {
		if k.visible(scope(&items[i])) {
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

// matchesSelector evaluates a label selector: comma-separated terms that must
// all match.
func matchesSelector(labels map[string]string, selector string) bool {
	for _, term := range selectorTerm.FindAllString(selector, -1) {
		term = strings.TrimSpace(term)
		if term != "" && !matchesTerm(labels, term) {
			return false
		}
	}

	return true
}

// selectorTerm is one term of a selector. A comma ends it unless the comma is
// inside the parentheses of a set.
var selectorTerm = regexp.MustCompile(`[^,(]+(\([^)]*\))?`)

// setTerm is the set-based selector form: key in (a,b) or key notin (a,b).
var setTerm = regexp.MustCompile(`^(\S+)\s+(in|notin|notIn)\s*\(([^()]*)\)$`)

// matchesTerm evaluates one selector term: k=v, k!=v, k (exists) or a setTerm.
// gcloud writes "k = v" with spaces.
func matchesTerm(labels map[string]string, term string) bool {
	if m := setTerm.FindStringSubmatch(term); m != nil {
		value, present := labels[m[1]]
		listed := present && slices.ContainsFunc(strings.Split(m[3], ","), func(v string) bool {
			return strings.TrimSpace(v) == value
		})

		return listed == (m[2] == "in")
	}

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
		_, err := h.v1JobTarget(r, p.jobName(p.name))

		return err == nil
	}

	if _, err := h.v1ServiceTarget(r, p.serviceName(p.name)); err != nil {
		return false
	}

	return h.iamRival == nil || !h.iamRival(r.Context(), p.project, p.location, p.name)
}

// v1ServiceTarget finds the service that a v1 IAM call may address by that full
// name. A v1 create with no regional host or location label (Terraform behind an
// endpoint override) names no region, so such a service answers for any location
// of its project, always with the same policy.
func (h *Handler) v1ServiceTarget(r *http.Request, name string) (string, error) {
	key, err := h.serviceTarget(r, name)
	if !cerrors.IsNotFound(err) {
		return key, err
	}

	s, bareErr := h.cr.GetService(inProjectOf(r.Context(), name), lastSegment(name))
	if bareErr == nil && s.LocationDefaulted {
		return serviceIAMKey(s), nil
	}

	return "", err
}

// v1JobTarget is v1ServiceTarget for a job.
func (h *Handler) v1JobTarget(r *http.Request, name string) (string, error) {
	key, err := h.jobTarget(r, name)
	if !cerrors.IsNotFound(err) {
		return key, err
	}

	j, bareErr := h.cr.GetJob(inProjectOf(r.Context(), name), lastSegment(name))
	if bareErr == nil && j.LocationDefaulted {
		return jobIAMKey(j), nil
	}

	return "", err
}

// inProjectOf scopes a bare id lookup to the project of a full resource name.
func inProjectOf(ctx context.Context, name string) context.Context {
	project, _, _ := strings.Cut(strings.TrimPrefix(name, "projects/"), "/")

	return projectctx.WithProject(ctx, project)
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
		h.serveIam(w, r, &p, p.serviceName(p.name), h.v1ServiceTarget)
	case p.action != "":
		h.serveIam(w, r, &p, p.jobName(p.name), h.v1JobTarget)
	case r.Method == http.MethodGet:
		k := knRequest{project: p.project, region: strings.TrimSuffix(p.location, "-")}
		h.knListServices(w, r, &k)
	default:
		knMethodNotAllowed(w)
	}
}
