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
//	snapshots    create/get/list/delete
//
// The provider holds the topics with their message logs, and the schemas. The
// delivery to subscriptions (independent fan-out, ordering keys, snapshots,
// seek) is modeled in this handler.
package pubsub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpenum"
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
	reasonInternal           = "INTERNAL"

	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
	// maxPublishBodyBytes leaves room for a 10 MB payload in base64.
	maxPublishBodyBytes = 16 << 20

	partsTypeOnly = 2 // /v1/projects/{p}/{type}
	partsResource = 3 // /v1/projects/{p}/{type}/{name}
	partsNested   = 4 // /v1/projects/{p}/{type}/{name}/{subtype}
)

// Matches accepts /v1/projects/{p}/{topics|subscriptions|snapshots}[...].
func (*Handler) Matches(r *http.Request) bool {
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

		h.serveCollection(w, r, project, bareType)

		return
	}

	name, action := splitColon(parts[2])

	// 4-segment nested collections: topics/{t}/subscriptions|snapshots.
	if len(parts) >= partsNested {
		sub, _ := splitColon(parts[3])
		h.serveNested(w, r, project, bareType, name, sub)

		return
	}

	switch bareType {
	case resTopics:
		h.serveTopic(w, r, project, name, action)
	case resSubscriptions:
		h.serveSubscription(w, r, project, name, action)
	case resSnapshots:
		h.serveSnapshot(w, r, project, name, action)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown resource type: "+bareType)
	}
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, project, resType string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	switch resType {
	case resTopics:
		h.listTopics(w, r)
	case resSubscriptions:
		h.listSubscriptions(w, r, project)
	case resSnapshots:
		h.listSnapshots(w, r, project)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown collection type")
	}
}

// serveNested handles topics/{t}/subscriptions and topics/{t}/snapshots list.
func (h *Handler) serveNested(w http.ResponseWriter, r *http.Request, project, bareType, name, sub string) {
	if bareType != resTopics || r.Method != http.MethodGet {
		writeError(w, http.StatusNotFound, reasonNotFound, "unsupported nested path")
		return
	}

	switch sub {
	case resSubscriptions:
		h.listTopicSubscriptions(w, r, project, name)
	case resSnapshots:
		h.listTopicSnapshots(w, project, name)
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

func pageSize(r *http.Request) int {
	if v := r.URL.Query().Get("pageSize"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}

	return 0
}

func encodeData(raw string) string {
	return base64.StdEncoding.EncodeToString([]byte(raw))
}

// decodeData tolerates unencoded payloads: some test clients send raw JSON.
func decodeData(data string) string {
	if b, err := base64.StdEncoding.DecodeString(data); err == nil {
		return string(b)
	}

	return data
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSONLimit(w, r, v, maxBodyBytes)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid JSON: "+err.Error())
		return false
	}

	return true
}

// normalizeEnums turns the enum numbers the cloud.google.com/go/pubsub REST
// clients send into the names the handler reads.
func normalizeEnums(w http.ResponseWriter, r *http.Request, f gcpenum.Fields) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err == nil {
		raw, err = gcpenum.Normalize(raw, f)
	}

	if err != nil {
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, "invalid JSON: "+err.Error())
		return false
	}

	r.Body = io.NopCloser(bytes.NewReader(raw))

	return true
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
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, reasonNotFound, msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, reasonAlreadyExists, msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, reasonInvalidArgument, msg)
	case cerrors.IsFailedPrecondition(err):
		writeError(w, http.StatusBadRequest, reasonFailedPrecondition, msg)
	default:
		writeError(w, http.StatusInternalServerError, reasonInternal, msg)
	}
}
