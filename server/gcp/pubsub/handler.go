// Package pubsub implements the GCP Pub/Sub v1 REST API as a server.Handler.
// Real google.golang.org/api/pubsub/v1 and cloud.google.com/go/pubsub clients
// configured with a custom endpoint hit this handler the same way they hit
// pubsub.googleapis.com.
//
// Coverage:
//
//	topics       create/get/list/delete/publish, getIamPolicy/setIamPolicy/testIamPermissions,
//	             topics.subscriptions.list, topics.snapshots.list
//	subscriptions create/get/list/delete, pull/acknowledge/modifyAckDeadline/
//	             modifyPushConfig/seek, getIamPolicy/setIamPolicy/testIamPermissions
//	snapshots    create/get/list/patch/delete
//
// The provider holds the topics with their message logs, the schemas, the
// subscriptions with their cursors and the snapshots. The delivery to push
// endpoints and triggers is still in this handler.
package pubsub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	pathPrefix = "/v1/projects/"

	resTopics        = "topics"
	resSubscriptions = "subscriptions"
	resSnapshots     = "snapshots"
	resSchemas       = "schemas"

	verbGetIamPolicy       = "getIamPolicy"
	verbSetIamPolicy       = "setIamPolicy"
	verbTestIamPermissions = "testIamPermissions"

	reasonNotFound           = "NOT_FOUND"
	reasonInvalidArgument    = "INVALID_ARGUMENT"
	reasonMethodNotAllowed   = "METHOD_NOT_ALLOWED"
	reasonAlreadyExists      = "ALREADY_EXISTS"
	reasonFailedPrecondition = "FAILED_PRECONDITION"

	contentTypeJSON = "application/json"

	partsTypeOnly = 2 // /v1/projects/{p}/{type}
	partsResource = 3 // /v1/projects/{p}/{type}/{name}
	partsNested   = 4 // /v1/projects/{p}/{type}/{name}/{subtype}
)

// claims accepts /v1/projects/{p}/{topics|subscriptions|snapshots}[...].
func (*Handler) claims(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, pathPrefix) {
		return false
	}

	parts := splitPath(r.URL.Path)
	if len(parts) < partsTypeOnly {
		return false
	}

	t, _ := splitColon(parts[1])

	return t == resTopics || t == resSubscriptions || t == resSnapshots || t == resSchemas
}

// Routes declares the topics, subscriptions, snapshots and schemas.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.PubSubAPI,
		sharedpath.ProjectRoutes("pubsub", h.claims, resTopics, resSubscriptions, resSnapshots, resSchemas,
			resSchemas+":"+verbValidate, resSchemas+":validateMessage"))
}

// ServeHTTP routes by URL shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := splitPath(r.URL.Path)
	if len(parts) < partsTypeOnly {
		writeError(w, http.StatusNotFound, reasonNotFound, "unsupported path")
		return
	}

	project := parts[0]
	r = r.WithContext(scope.WithProject(r.Context(), project))
	bareType, typeAction := splitColon(parts[1])

	if bareType == resSchemas {
		h.serveSchemas(w, r, parts, typeAction)
		return
	}

	if len(parts) == partsTypeOnly {
		if typeAction != "" {
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
			return
		}

		h.serveCollection(w, r, bareType)

		return
	}

	name, action := splitColon(parts[2])

	// 4-segment nested collections: topics/{t}/subscriptions|snapshots.
	if len(parts) >= partsNested {
		sub, _ := splitColon(parts[3])
		h.serveNested(w, r, bareType, name, sub)

		return
	}

	switch bareType {
	case resTopics:
		h.serveTopic(w, r, name, action)
	case resSubscriptions:
		h.serveSubscription(w, r, name, action)
	case resSnapshots:
		h.serveSnapshot(w, r, name, action)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown resource type: "+bareType)
	}
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, resType string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	switch resType {
	case resTopics:
		h.listTopics(w, r)
	case resSubscriptions:
		h.listSubscriptions(w, r)
	case resSnapshots:
		h.listSnapshots(w, r)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown collection type")
	}
}

// serveNested handles topics/{t}/subscriptions and topics/{t}/snapshots list.
func (h *Handler) serveNested(w http.ResponseWriter, r *http.Request, bareType, name, sub string) {
	if bareType != resTopics || r.Method != http.MethodGet {
		writeError(w, http.StatusNotFound, reasonNotFound, "unsupported nested path")
		return
	}

	switch sub {
	case resSubscriptions:
		h.listTopicSubscriptions(w, r, name)
	case resSnapshots:
		h.listTopicSnapshots(w, r, name)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unsupported nested collection: "+sub)
	}
}

func splitPath(p string) []string {
	rest := strings.TrimPrefix(p, pathPrefix)
	if rest == "" {
		return nil
	}

	return strings.Split(rest, "/")
}

// splitColon separates a "name:action" segment into its parts.
func splitColon(s string) (name, action string) {
	if i := strings.Index(s, ":"); i >= 0 {
		return s[:i], s[i+1:]
	}

	return s, ""
}

func topicName(project, name string) string {
	return "projects/" + project + "/topics/" + name
}

func subscriptionName(project, name string) string {
	return "projects/" + project + "/subscriptions/" + name
}

func snapshotName(project, name string) string {
	return "projects/" + project + "/snapshots/" + name
}

// maskFromRequest resolves the patch field mask, preferring the JSON body
// updateMask (Go SDK path) and falling back to the ?updateMask= query parameter
// that terraform and gcloud send. GCP field masks are comma-separated.
func maskFromRequest(r *http.Request, bodyMask string) []string {
	mask := bodyMask
	if mask == "" {
		mask = r.URL.Query().Get("updateMask")
	}

	return parseMask(mask)
}

// parseMask splits a comma-separated updateMask into trimmed, non-empty paths.
func parseMask(mask string) []string {
	parts := strings.Split(mask, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}

	return out
}

// shortName returns the trailing segment of a resource path.
func shortName(full string) string {
	if i := strings.LastIndex(full, "/"); i >= 0 {
		return full[i+1:]
	}

	return full
}

// pageSizeOrErr reads the int32 ?pageSize. Absent and 0 both mean the default
// size. It writes the error and reports false for any other bad value.
func pageSizeOrErr(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("pageSize")
	if v == "" {
		return 0, true
	}

	n, err := parsePageSize(v)
	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, err.Error())
		return 0, false
	}

	return n, true
}

// pageSizeError says why the text of a page size cannot be decoded.
type pageSizeError string

func (e pageSizeError) Error() string { return string(e) }

// parsePageSize decodes the text of a page size.
func parsePageSize(v string) (int, error) {
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		return 0, pageSizeError(fmt.Sprintf("Invalid value at 'page_size' (TYPE_INT32), %q", v))
	}

	if n < 0 {
		return 0, pageSizeError(fmt.Sprintf("page_size must not be negative, got %d", n))
	}

	return int(n), nil
}

func encodeData(raw string) string {
	return base64.StdEncoding.EncodeToString([]byte(raw))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, reason, msg string, details ...any) {
	wire.NoteError(w, reason, msg)

	body := map[string]any{
		"code":    status,
		"message": msg,
		"status":  reason,
	}
	if len(details) > 0 {
		body["details"] = details
	}

	writeJSON(w, status, map[string]any{"error": body})
}

// writeErr maps a CloudEmu canonical error to the matching GCP HTTP status and
// reason. The wire message is cerrors.Message(err): the error's human-readable
// text without the canonical code prefix (e.g. "topic x not found", not
// "NotFound: topic x not found"), matching every other cloud's wire handlers,
// which never leak the internal error-taxonomy name into the message an SDK
// surfaces to the caller.
func writeErr(w http.ResponseWriter, err error) {
	e := gcprest.Errors().Resolve(err)
	writeError(w, e.HTTP, e.Status, cerrors.Message(err))
}
