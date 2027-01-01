// Package cloudrun implements the GCP Cloud Run Admin API v2 REST surface as a
// server.Handler. Real cloud.google.com/go/run/apiv2 clients (and the gcloud
// CLI) configured with a custom endpoint hit this handler the same way they hit
// run.googleapis.com.
//
// Scope covers both surfaces: Jobs (run-to-completion) and Services (HTTP
// ingress / revisions / traffic).
//
// Coverage:
//
//	POST   /v2/projects/{p}/locations/{l}/jobs?jobId={id}                : Jobs.Create (LRO)
//	GET    /v2/projects/{p}/locations/{l}/jobs/{job}                     : Jobs.Get
//	GET    /v2/projects/{p}/locations/{l}/jobs                           : Jobs.List
//	PATCH  /v2/projects/{p}/locations/{l}/jobs/{job}                     : Jobs.Patch (LRO)
//	DELETE /v2/projects/{p}/locations/{l}/jobs/{job}                     : Jobs.Delete (LRO)
//	POST   /v2/projects/{p}/locations/{l}/jobs/{job}:run                 : Jobs.Run (LRO)
//	GET    /v2/projects/{p}/locations/{l}/jobs/{job}/executions          : Executions.List
//	GET    /v2/projects/{p}/locations/{l}/jobs/{job}/executions/{exec}   : Executions.Get
//	DELETE /v2/projects/{p}/locations/{l}/jobs/{job}/executions/{exec}   : Executions.Delete (LRO)
//	POST   /v2/projects/{p}/locations/{l}/jobs/{job}/executions/{exec}:cancel : Executions.Cancel (LRO)
//	GET    /v2/projects/{p}/locations/{l}/jobs/{job}/executions/{exec}/tasks[/{task}] : Tasks.{List,Get}
//	POST   /v2/projects/{p}/locations/{l}/jobs/{job}:{get,set}IamPolicy  : Jobs IAM
//	POST   /v2/projects/{p}/locations/{l}/services?serviceId={id}        : Services.Create (LRO)
//	GET    /v2/projects/{p}/locations/{l}/services/{svc}                 : Services.Get
//	GET    /v2/projects/{p}/locations/{l}/services                       : Services.List
//	PATCH  /v2/projects/{p}/locations/{l}/services/{svc}                 : Services.Patch (LRO)
//	DELETE /v2/projects/{p}/locations/{l}/services/{svc}                 : Services.Delete (LRO)
//	GET    /v2/projects/{p}/locations/{l}/services/{svc}/revisions[/{r}] : Revisions.{List,Get}
//	DELETE /v2/projects/{p}/locations/{l}/services/{svc}/revisions/{r}   : Revisions.Delete (LRO)
//	POST   /v2/projects/{p}/locations/{l}/services/{svc}:{get,set}IamPolicy : Services IAM
//	GET    /v2/projects/{p}/locations/{l}/operations/{op}                : Poll an LRO
//
//	GET    /v2/…/operations[/{op}], POST …/operations/{op}:wait         : Operations
//	       /apis/{serving.knative.dev,run.googleapis.com}/v1/namespaces/…  : Knative v1 (knative.go)
//	       /v1/projects/{p}/locations[/{l}/services…]                      : v1 lists and IAM
//
// All mutating endpoints return google.longrunning.Operation envelopes with
// done=true so SDK pollers terminate on the first response.
//
// A deployed service is also invocable directly: a request addressed to its
// generated *.run.app host (any path, any method; see invoke.go) is routed
// to the service and executed, independent of the Admin API path above. Real
// Cloud Run enforces IAM run.invoker on the serving path for a non-public
// service; CloudEmu accepts any credentials (SigV4/OAuth tokens are parsed,
// never verified; see server/gcp/gcp.go), so every service is invocable
// unauthenticated here regardless of its real ingress/IAM configuration.
package cloudrun

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	pathPrefix         = "/v2/projects/"
	locationsSeg       = "locations"
	jobsSeg            = "jobs"
	servicesSeg        = "services"
	executionsSeg      = "executions"
	revisionsSeg       = "revisions"
	tasksSeg           = "tasks"
	actionCancel       = "cancel"
	operationsSeg      = "operations"
	actionRun          = "run"
	actionGetIamPolicy = "getIamPolicy"
	actionSetIamPolicy = "setIamPolicy"
	actionTestIamPerms = "testIamPermissions"
	contentTypeJSON    = "application/json"
	maxBodyBytes       = 1 << 20
	jobTypeURL         = "type.googleapis.com/google.cloud.run.v2.Job"
	execTypeURL        = "type.googleapis.com/google.cloud.run.v2.Execution"
	serviceTypeURL     = "type.googleapis.com/google.cloud.run.v2.Service"
	taskTypeURL        = "type.googleapis.com/google.cloud.run.v2.Task"
	revisionTypeURL    = "type.googleapis.com/google.cloud.run.v2.Revision"
)

// Handler serves Cloud Run Admin API v2 requests against a CloudRun driver.
type Handler struct {
	cr driver.CloudRun
	// iam stores job and service IAM policies keyed by canonical name.
	iam gcpiam.Store
	// iamRival reports whether another service that shares the v1
	// services/{s}:verb path shape holds that exact resource.
	iamRival func(project, location, id string) bool
}

// New returns a Cloud Run handler backed by cr.
func New(cr driver.CloudRun) *Handler {
	return &Handler{cr: cr}
}

// SetIAMStore wires the shared resource IAM store.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// SetServiceIAMRival makes unhinted v1 service IAM calls yield to another
// service (Dataproc Metastore) that holds a same-named resource.
func (h *Handler) SetServiceIAMRival(f func(project, location, id string) bool) {
	h.iamRival = f
}

// claims accepts Cloud Run v2 job and service paths, plus
// any request addressed to a deployed service's generated *.run.app host. The
// locations+{jobs,services} guard keeps the Admin API paths
// disjoint from Cloud Logging's /v2/projects/{p}/logs paths.
func (h *Handler) claims(r *http.Request) bool {
	if isServiceHost(r.Host) {
		return true
	}

	if isKnativePath(r.URL.Path) || h.matchesProjectsV1(r) {
		return true
	}

	p, ok := parsePath(r.URL.Path)

	return ok && p.kind != operationsSeg // OperationsHandler
}

// Routes declares the hosts of the deployed services, the Knative API and,
// shared, the services, jobs and locations.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		{Service: sharedpath.CloudRun, Match: server.Match{Hosts: []string{"*" + serviceHostMarker}}, Owns: h.claims},
		{Service: sharedpath.CloudRun, Match: server.Match{PathPrefix: servingPrefix}, Owns: h.claims},
		{Service: sharedpath.CloudRun, Match: server.Match{PathPrefix: runPrefix}, Owns: h.claims},
		sharedpath.Shared(servicesSeg).Choose(sharedpath.CloudRun, h.claims),
		sharedpath.Shared(jobsSeg).Choose(sharedpath.CloudRun, h.claims),
		sharedpath.Locations().Choose(sharedpath.CloudRun, h.claims),
	})
}

// ServeHTTP routes by URL shape, or to a service invoke when the request
// addresses a generated service host.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isServiceHost(r.Host) {
		h.serveServiceInvoke(w, r)
		return
	}

	if isKnativePath(r.URL.Path) {
		h.serveKnative(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, projectsV1Prefix) {
		h.serveProjectsV1(w, r)
		return
	}

	p, ok := parsePath(r.URL.Path)
	if !ok || p.noMethod {
		writeNoMethod(w, r)
		return
	}

	if p.kind == servicesSeg {
		h.serveServices(w, r, &p)
		return
	}

	h.serveJobs(w, r, &p)
}

// serveJobs routes the jobs surface.
func (h *Handler) serveJobs(w http.ResponseWriter, r *http.Request, p *crPath) {
	switch {
	case p.action != "":
		h.serveJobAction(w, r, p)
	case p.sub == executionsSeg:
		h.serveExecutions(w, r, p)
	case p.name != "":
		h.serveJobItem(w, r, p)
	default:
		h.serveJobCollection(w, r, p)
	}
}

func (h *Handler) serveJobAction(w http.ResponseWriter, r *http.Request, p *crPath) {
	switch p.action {
	case actionRun:
		h.run(w, r, p)
	case actionGetIamPolicy, actionSetIamPolicy, actionTestIamPerms:
		h.serveIam(w, r, p, p.jobName(p.name), h.jobTarget)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown method: "+p.action)
	}
}

func (h *Handler) serveJobItem(w http.ResponseWriter, r *http.Request, p *crPath) {
	switch r.Method {
	case http.MethodGet:
		h.getJob(w, r, p)
	case http.MethodPatch:
		h.updateJob(w, r, p)
	case http.MethodDelete:
		h.deleteJob(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *Handler) serveJobCollection(w http.ResponseWriter, r *http.Request, p *crPath) {
	switch r.Method {
	case http.MethodPost:
		h.create(w, r, p)
	case http.MethodGet:
		h.list(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, p *crPath) {
	var body jobResource
	if !decodeJSON(w, r, msgJob, &body) {
		return
	}

	name := r.URL.Query().Get("jobId")
	if name == "" {
		name = lastSegment(body.Name)
	}

	cfg := jobConfigFromWire(name, &body)
	cfg.ValidateOnly = validateOnly(r)
	cfg.Location = p.location
	cfg.Project = p.project

	job, err := h.cr.CreateJob(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeDoneOp(w, r, toJobResource(job, p), jobTypeURL)
}

func (h *Handler) updateJob(w http.ResponseWriter, r *http.Request, p *crPath) {
	var body jobResource
	if !decodeJSON(w, r, msgJob, &body) {
		return
	}

	cfg := jobConfigFromWire(p.name, &body)
	cfg.ValidateOnly = validateOnly(r)
	cfg.AllowMissing = boolParam(r, "allowMissing")
	cfg.Location = p.location
	cfg.Project = p.project

	job, err := h.cr.UpdateJob(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeDoneOp(w, r, toJobResource(job, p), jobTypeURL)
}

func (h *Handler) getJob(w http.ResponseWriter, r *http.Request, p *crPath) {
	job, err := h.cr.GetJob(r.Context(), p.jobName(p.name))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toJobResource(job, p))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, p *crPath) {
	jobs, err := h.cr.ListJobs(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	jobs = slices.DeleteFunc(jobs, func(j driver.Job) bool {
		return j.Project != p.project || (p.location != wildcardID && j.Location != p.location)
	})

	items, next, err := pageConvert(h.cr, r, jobs, func(j *driver.Job) jobResource { return toJobResource(j, p.at(j.Location)) })
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listJobsResponse{Jobs: items, NextPageToken: next})
}

// deleteJob inlines the deleted job in the LRO response, matching real Cloud
// Run's Jobs.Delete (whose operation resolves to the removed Job, as the GAPIC
// DeleteJobOperation.Wait expects).
func (h *Handler) deleteJob(w http.ResponseWriter, r *http.Request, p *crPath) {
	opts := deleteOptions(r)

	job, err := h.cr.DeleteJobWithOptions(r.Context(), p.jobName(p.name), opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.forgetJob(r.Context(), job, opts.ValidateOnly)

	writeDoneOp(w, r, toJobResource(job, p), jobTypeURL)
}

func (h *Handler) run(w http.ResponseWriter, r *http.Request, p *crPath) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	var body runRequest
	if !decodeOptionalJSON(w, r, msgRunJob, &body) {
		return
	}

	exec, err := h.cr.RunJobWithOptions(r.Context(), p.jobName(p.name), runOptionsFromWire(&body, validateOnly(r)))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeDoneOp(w, r, toExecutionResource(exec, p), execTypeURL)
}

// serveExecutions routes the executions sub-collection, its items, their
// :cancel action and their tasks.
func (h *Handler) serveExecutions(w http.ResponseWriter, r *http.Request, p *crPath) {
	switch {
	case p.tasks && p.taskName != "":
		h.getTask(w, r, p)
	case p.tasks:
		h.listTasks(w, r, p)
	case p.subOp != "":
		h.serveExecutionAction(w, r, p)
	case p.subName != "":
		h.serveExecutionItem(w, r, p)
	default:
		h.listExecutions(w, r, p)
	}
}

func (h *Handler) serveExecutionItem(w http.ResponseWriter, r *http.Request, p *crPath) {
	switch r.Method {
	case http.MethodGet:
		h.getExecution(w, r, p)
	case http.MethodDelete:
		h.deleteExecution(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *Handler) serveExecutionAction(w http.ResponseWriter, r *http.Request, p *crPath) {
	if p.subOp != actionCancel {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown method: "+p.subOp)
		return
	}

	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	var body struct {
		Etag         string `json:"etag"`
		ValidateOnly bool   `json:"validateOnly"`
	}

	if !decodeOptionalJSON(w, r, msgCancelExecution, &body) {
		return
	}

	exec, err := h.cr.CancelExecutionWithOptions(r.Context(), p.executionName(),
		driver.CancelOptions{Etag: body.Etag, ValidateOnly: body.ValidateOnly || validateOnly(r)})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeDoneOp(w, r, toExecutionResource(exec, p), execTypeURL)
}

func (h *Handler) deleteExecution(w http.ResponseWriter, r *http.Request, p *crPath) {
	exec, err := h.cr.DeleteExecutionWithOptions(r.Context(), p.executionName(), deleteOptions(r))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeDoneOp(w, r, toExecutionResource(exec, p), execTypeURL)
}

func (h *Handler) getTask(w http.ResponseWriter, r *http.Request, p *crPath) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	exec, err := h.cr.GetExecution(r.Context(), p.executionName())
	if err != nil {
		writeErr(w, err)
		return
	}

	t, err := h.cr.GetExecutionTask(r.Context(), p.executionName(), p.executionName()+"/tasks/"+p.taskName)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toTaskResource(t, exec, p))
}

func (h *Handler) listTasks(w http.ResponseWriter, r *http.Request, p *crPath) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	if p.location == wildcardID || p.name == wildcardID || p.subName == wildcardID {
		h.listTasksWildcard(w, r, p)
		return
	}

	exec, err := h.cr.GetExecution(r.Context(), p.executionName())
	if err != nil {
		writeErr(w, err)
		return
	}

	tasks, err := h.cr.ListTasks(r.Context(), p.executionName())
	if err != nil {
		writeErr(w, err)
		return
	}

	items, next, err := pageConvert(h.cr, r, tasks, func(t *driver.Task) taskResource { return toTaskResource(t, exec, p) })
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listTasksResponse{Tasks: items, NextPageToken: next})
}

func (h *Handler) listTasksWildcard(w http.ResponseWriter, r *http.Request, p *crPath) {
	tasks, err := h.cr.ListTasks(r.Context(), p.executionName())
	if err != nil {
		writeErr(w, err)
		return
	}

	var all []taskResource

	// A task resource takes its timestamps and template from its execution,
	// which is read once for each execution in the list.
	execs := map[string]*driver.Execution{}

	for i := range tasks {
		t := &tasks[i]
		at := p.at(t.Location)
		name := at.jobName(t.Job) + "/executions/" + t.Execution

		e := execs[name]
		if e == nil {
			if e, err = h.cr.GetExecution(r.Context(), name); err != nil {
				writeErr(w, err)
				return
			}

			execs[name] = e
		}

		all = append(all, toTaskResource(t, e, at))
	}

	items, next, err := pageConvert(h.cr, r, all, func(t *taskResource) taskResource { return *t })
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listTasksResponse{Tasks: items, NextPageToken: next})
}

func (h *Handler) getExecution(w http.ResponseWriter, r *http.Request, p *crPath) {
	exec, err := h.cr.GetExecution(r.Context(), p.executionName())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, toExecutionResource(exec, p))
}

func (h *Handler) listExecutions(w http.ResponseWriter, r *http.Request, p *crPath) {
	job := p.jobName(p.name)

	listPaged(h, w, r,
		func() ([]driver.Execution, error) { return h.cr.ListExecutions(r.Context(), job) },
		func(e *driver.Execution) executionResource { return toExecutionResource(e, p.at(e.Location)) },
		func(items []executionResource, next string) listExecutionsResponse {
			return listExecutionsResponse{Executions: items, NextPageToken: next}
		})
}

// crPath holds the parsed components of a Cloud Run v2 URL.
type crPath struct {
	project  string
	location string
	kind     string // jobs | services | operations
	name     string // job / service / operation id
	sub      string // executions | revisions
	subName  string // execution / revision id
	subOp    string // cancel (on an execution)
	tasks    bool   // .../executions/{e}/tasks
	taskName string // task id
	action   string // run | getIamPolicy | setIamPolicy | testIamPermissions
	noMethod bool   // no API method has this path
}

// parsePath extracts components from a Cloud Run v2 URL, returning ok=false for
// any path this handler does not serve. A path below a Cloud Run collection that
// the API does not define is this handler's too, with noMethod set.
func parsePath(path string) (crPath, bool) {
	if !strings.HasPrefix(path, pathPrefix) {
		return crPath{}, false
	}

	parts := strings.Split(strings.TrimPrefix(path, pathPrefix), "/")

	const (
		minParts = 4 // {project}/locations/{location}/{kind}
		idxScope = 1
		idxKind  = 3
	)

	if len(parts) < minParts || parts[idxScope] != locationsSeg {
		return crPath{}, false
	}

	p := crPath{project: parts[0], location: parts[2], kind: parts[idxKind]}

	switch p.kind {
	case operationsSeg, jobsSeg, servicesSeg:
		p.noMethod = !parseTail(parts[minParts:], &p)

		return p, true
	default:
		return crPath{}, false
	}
}

// parseTail reads the {name}[:action] and sub-collection segments after the
// kind. It reports whether they spell a path of the API: an extra, empty or
// misplaced segment does not, so it cannot act on the resource before it.
func parseTail(tail []string, p *crPath) bool {
	if len(tail) == 0 {
		return true // collection
	}

	var ok bool
	if p.name, p.action, ok = splitVerb(tail[0]); !ok {
		return false
	}

	if len(tail) == 1 {
		return true
	}

	p.sub = tail[1]

	const idxSubName = 2

	return p.action == "" && p.sub != "" && p.sub == childSeg(p.kind) && parseChild(tail[idxSubName:], p)
}

// childSeg is the sub-collection of a kind ("" for none).
func childSeg(kind string) string {
	switch kind {
	case jobsSeg:
		return executionsSeg
	case servicesSeg:
		return revisionsSeg
	default:
		return ""
	}
}

// parseChild reads the segments after .../executions or .../revisions. Only an
// execution has verbs and tasks.
func parseChild(tail []string, p *crPath) bool {
	if len(tail) == 0 {
		return true
	}

	var ok bool
	if p.subName, p.subOp, ok = splitVerb(tail[0]); !ok {
		return false
	}

	if len(tail) == 1 {
		return p.subOp == "" || p.sub == executionsSeg
	}

	const taskItem = 3 // {execution}/tasks/{task}

	p.tasks = p.sub == executionsSeg && p.subOp == "" && tail[1] == tasksSeg
	if len(tail) == taskItem {
		p.taskName = tail[taskItem-1]

		return p.tasks && p.taskName != ""
	}

	return p.tasks && len(tail) < taskItem
}

// splitVerb splits a {name}[:verb] segment. It reports false when the name, or
// the verb after a colon, is empty.
func splitVerb(s string) (name, verb string, ok bool) {
	name, verb, found := splitColon(s)

	return name, verb, name != "" && (!found || verb != "")
}

func splitColon(s string) (base, action string, ok bool) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return s, "", false
	}

	return s[:i], s[i+1:], true
}

func lastSegment(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}

	return name
}

// at returns p addressed to location, for resources listed across regions.
func (p *crPath) at(location string) *crPath {
	cp := *p
	cp.location = location

	return &cp
}

// parent is the location of p.
func (p *crPath) parent() string {
	return "projects/" + p.project + "/locations/" + p.location
}

func (p *crPath) jobName(id string) string {
	return "projects/" + p.project + "/locations/" + p.location + "/jobs/" + id
}

// executionName is the name of the execution the path addresses.
func (p *crPath) executionName() string { return p.jobName(p.name) + "/executions/" + p.subName }

func (p *crPath) serviceName(id string) string {
	return "projects/" + p.project + "/locations/" + p.location + "/services/" + id
}

// paginate resolves pageSize / pageToken query params into the bounds of the
// requested page over a total-length slice, plus the next page token (empty on
// the last page).
func paginate(cr pageSizer, total int, r *http.Request) (indices []int, next string, err error) {
	size, err := pageSize(cr, r)
	if err != nil {
		return nil, "", err
	}

	start, err := pageStart(r)
	if err != nil {
		return nil, "", err
	}

	if start > total {
		start = total
	}

	// Compared with what is left, so a huge pageSize cannot overflow.
	end := total
	if size < total-start {
		end = start + size
		next = encodePageToken(end, r.URL.Path)
	}

	indices = make([]int, 0, end-start)
	for i := start; i < end; i++ {
		indices = append(indices, i)
	}

	return indices, next, nil
}

// pageSizer is the rule for the size of a page.
type pageSizer interface {
	ListPageSize(size int) (int, error)
}

// pageSize reads the pageSize parameter, an int32. An absent one is 0, which
// asks for the default.
func pageSize(cr pageSizer, r *http.Request) (int, error) {
	raw := r.URL.Query().Get("pageSize")
	if raw == "" {
		return cr.ListPageSize(0)
	}

	const decimal, int32Bits = 10, 32

	n, err := strconv.ParseInt(raw, decimal, int32Bits)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "Invalid value at 'page_size' (TYPE_INT32), %q", raw)
	}

	return cr.ListPageSize(int(n))
}

// pageStart reads the start offset from the pageToken parameter.
func pageStart(r *http.Request) (int, error) {
	token := r.URL.Query().Get("pageToken")
	if token == "" {
		return 0, nil
	}

	start, ok := decodePageToken(token, r.URL.Path)
	if !ok {
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"page_token: %q is not a token returned by a previous call that lists this collection.", token)
	}

	return start, nil
}

// encodePageToken returns the opaque token for the page of the collection at
// path that starts at offset. It carries the path because a token is valid only
// for the list that returned it.
func encodePageToken(offset int, path string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(offset) + " " + path))
}

func decodePageToken(token, path string) (offset int, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, false
	}

	start, listed, _ := strings.Cut(string(raw), " ")
	offset, err = strconv.Atoi(start)

	return offset, err == nil && offset > 0 && listed == path
}

// listPaged serves a GET sub-collection endpoint (revisions, executions): it
// guards the method, fetches the driver slice, paginates + converts each element
// to its wire shape, and writes the envelope built by wrap. list, conv, and wrap
// are the only parts that vary between endpoints.
func listPaged[D, W, R any](
	h *Handler,
	w http.ResponseWriter,
	r *http.Request,
	list func() ([]D, error),
	conv func(*D) W,
	wrap func(items []W, next string) R,
) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	ds, err := list()
	if err != nil {
		writeErr(w, err)
		return
	}

	items, next, err := pageConvert(h.cr, r, ds, conv)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, wrap(items, next))
}

// pageConvert selects the requested page over items and maps each element to
// its wire shape, returning the converted page and the next page token.
func pageConvert[S, W any](cr pageSizer, r *http.Request, items []S, conv func(*S) W) (page []W, next string, err error) {
	idx, next, err := paginate(cr, len(items), r)
	if err != nil {
		return nil, "", err
	}

	page = make([]W, 0, len(idx))
	for _, i := range idx {
		page = append(page, conv(&items[i]))
	}

	return page, next, nil
}

// decodeJSON reads the request body, which holds the API message msg, into v.
func decodeJSON(w http.ResponseWriter, r *http.Request, msg string, v any) bool {
	raw, ok := readBody(w, r)

	return ok && decodeBody(w, raw, msg, v)
}

// decodeOptionalJSON is decodeJSON for a request whose body may be empty.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, msg string, v any) bool {
	raw, ok := readBody(w, r)
	if ok && strings.TrimSpace(string(raw)) == "" {
		return true
	}

	return ok && decodeBody(w, raw, msg, v)
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON: "+err.Error())
		return nil, false
	}

	return raw, true
}

func decodeBody(w http.ResponseWriter, raw []byte, msg string, v any) bool {
	raw, err := normalizeBody(raw, msg)
	if err != nil {
		writeErr(w, err)
		return false
	}

	if err := json.Unmarshal(raw, v); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON: "+err.Error())
		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, reason, msg string) {
	wire.NoteError(w, reason, msg)
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"code": status, "message": msg, "status": reason},
	})
}

// writeNoMethod answers a request for a path that no API method has.
func writeNoMethod(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "NOT_FOUND", "The requested URL "+r.URL.Path+" was not found on this server.")
}

// writeErr maps a driver error to its wire envelope. The message is always
// cerrors.Message(err), never err.Error(). The latter would bake cloudemu's
// internal code-name prefix (e.g. "NotFound: ") into the message a real
// client sees, which no real Cloud Run response ever does.
func writeErr(w http.ResponseWriter, err error) {
	e := gcprest.Errors().Resolve(err)
	writeError(w, e.HTTP, e.Status, cerrors.Message(err))
}
