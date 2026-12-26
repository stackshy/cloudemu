// Package monitoring implements the GCP Cloud Monitoring REST API surface.
// cloud.google.com/go/monitoring uses gRPC, which is not served; this handler
// covers the REST equivalent (google.golang.org/api/monitoring/v3, gcloud and
// Terraform).
//
// Served under /v3/projects/{p}/: alertPolicies, timeSeries, metricDescriptors,
// monitoredResourceDescriptors, notificationChannels,
// notificationChannelDescriptors, uptimeCheckConfigs, groups, services (and
// their serviceLevelObjectives) and snoozes.
package monitoring

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 1 << 20

	statusInvalid = "INVALID_ARGUMENT"
	statusMissing = "NOT_FOUND"
	statusMethod  = "METHOD_NOT_ALLOWED"

	collTimeSeries = "timeSeries"
	segMembers     = "members"
)

// Handler serves GCP Cloud Monitoring REST requests. All state and rules live
// in the monitoring backend.
type Handler struct {
	mon mondriver.Monitoring
}

// New returns a Cloud Monitoring handler.
func New(m mondriver.Monitoring) *Handler {
	return &Handler{mon: m}
}

func collections() []string {
	return []string{
		collTimeSeries, mondriver.GCPAlertPolicies, mondriver.GCPMetricDescriptors, mondriver.GCPNotificationChannels,
		mondriver.GCPChannelDescriptors, mondriver.GCPMonitoredResourceDescriptors, mondriver.GCPUptimeCheckConfigs,
		mondriver.GCPGroups, mondriver.GCPServices, mondriver.GCPSnoozes,
	}
}

// Matches reports whether the handler serves r.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims returns true for the Cloud Monitoring collections under /v3/projects/.
func (*Handler) claims(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/v3/projects/")
	if !ok {
		return false
	}

	parts := strings.Split(rest, "/")

	return len(parts) > 1 && slices.Contains(collections(), parts[1])
}

// Routes declares the Monitoring collections of a project.
func (h *Handler) Routes() []server.Route {
	cs := collections()
	templates := make([]string, 0, len(cs))

	for _, c := range cs {
		templates = append(templates, "/v3/projects/{project}/"+c+"/**")
	}

	return sharedpath.Routes("monitoring", h.claims, templates...)
}

// route is a parsed resource path: the collection under parent and the
// resource id, empty for the collection itself.
type route struct {
	parent string
	kind   string
	id     string
	// members marks groups/{id}/members.
	members bool
}

func (rt route) name() string {
	return rt.parent + "/" + rt.kind + "/" + rt.id
}

func parseRoute(path string) (route, bool) {
	const (
		idxKind = 3
		idxID   = 4
		minLen  = 4
	)

	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < minLen {
		return route{}, false
	}

	rt := route{parent: parts[1] + "/" + parts[2], kind: parts[idxKind]}
	if len(parts) == minLen {
		return rt, true
	}

	// Metric types contain slashes.
	if rt.kind == mondriver.GCPMetricDescriptors {
		rt.id = strings.Join(parts[idxID:], "/")

		return rt, true
	}

	rt.id = parts[idxID]

	return subRoute(rt, parts[idxID+1:])
}

// subRoute resolves the segments after a resource id: group members, or a
// service's objectives.
func subRoute(rt route, rest []string) (route, bool) {
	switch {
	case len(rest) == 0:
		return rt, true
	case rt.kind == mondriver.GCPGroups && len(rest) == 1 && rest[0] == segMembers:
		rt.members = true

		return rt, true
	case rt.kind != mondriver.GCPServices || rest[0] != mondriver.GCPServiceObjectives:
		return route{}, false
	}

	sub := route{parent: rt.name(), kind: rest[0]}

	// What is left is the collection, optionally followed by an objective id.
	if len(rest) > 1 {
		sub.id = strings.Join(rest[1:], "/")
	}

	return sub, !strings.Contains(sub.id, "/")
}

// ServeHTTP routes by resource path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, statusMissing, "unknown path")
		return
	}

	gcp, ok := h.mon.(mondriver.GCPMonitoring)
	if !ok {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "Cloud Monitoring is not supported by this backend")
		return
	}

	switch {
	case rt.kind == collTimeSeries:
		serveTimeSeries(w, r, gcp, rt)
	case rt.members:
		listGroupMembers(w, r, gcp, rt)
	case rt.id == "":
		serveCollection(w, r, gcp, rt)
	default:
		serveResource(w, r, gcp, rt)
	}
}

func readOnly(kind string) bool {
	return kind == mondriver.GCPChannelDescriptors || kind == mondriver.GCPMonitoredResourceDescriptors
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, statusMethod, "method not allowed")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	dec := json.NewDecoder(r.Body)
	dec.UseNumber()

	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, statusInvalid, "Invalid JSON payload received: "+err.Error())
		return false
	}

	return true
}

func writeError(w http.ResponseWriter, status int, statusCode, msg string) {
	wire.NoteError(w, statusCode, msg)
	writeJSON(w, status, errorEnvelope{
		Error: errorBody{Code: status, Message: msg, Status: statusCode},
	})
}

func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, statusMissing, msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, statusInvalid, msg)
	case cerrors.IsFailedPrecondition(err):
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", msg)
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL", msg)
	}
}
