package opensearch

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20
)

// errorBody is the restJson1 error body. The SDK reads the X-Amzn-Errortype
// header to select a typed exception, falling back to the body's __type.
type errorBody struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

// errorTable holds the OpenSearch Service exceptions that differ from the shared ones.
// https://docs.aws.amazon.com/opensearch-service/latest/APIReference/API_CreateDomain.html
func errorTable() wire.Table[awsjson.Entry] {
	return awsjson.ByType(awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:          {Status: http.StatusConflict, Type: driver.ExResourceNotFound},
		cerrors.AlreadyExists:     {Status: http.StatusConflict, Type: driver.ExResourceAlreadyExists},
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: driver.ExInternal},
		cerrors.ResourceExhausted: {Status: http.StatusConflict, Type: driver.ExLimitExceeded},
	}, Reasons: map[string]awsjson.Entry{
		driver.ExInvalidPaginationToken: {Status: http.StatusBadRequest, Type: driver.ExInvalidPaginationToken},
		driver.ExDependencyFailure:      {Status: http.StatusFailedDependency, Type: driver.ExDependencyFailure},
		awsjson.ReasonMethodNotAllowed:  {Status: http.StatusMethodNotAllowed, Type: driver.ExValidation},
		awsjson.ReasonUnknownPath:       {Status: http.StatusNotFound, Type: driver.ExValidation},
	}}))
}

// Reasons of a data-plane request that fails before it is an operation.
const (
	reasonUnsupportedMedia = "UnsupportedMedia"
	reasonUnreadableBody   = "UnreadableBody"
)

// dataErrors holds the answers of a domain endpoint, whose statuses are those of
// a REST API and not the ones of the OpenSearch Service exceptions.
func dataErrors() wire.Table[awsjson.Entry] {
	return awsjson.RESTErrors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.Internal:          {Status: http.StatusInternalServerError, Type: driver.ExInternal},
		cerrors.Unimplemented:     {Status: http.StatusNotImplemented, Type: "NotImplementedException"},
		cerrors.ResourceExhausted: {Status: http.StatusTooManyRequests, Type: driver.ExLimitExceeded},
	}, Reasons: map[string]awsjson.Entry{
		driver.ExDependencyFailure:     {Status: http.StatusServiceUnavailable, Type: driver.ExDependencyFailure},
		driver.TypeIndexExists:         {Status: http.StatusBadRequest, Type: driver.TypeIndexExists},
		awsjson.ReasonMethodNotAllowed: {Status: http.StatusMethodNotAllowed, Type: driver.ExValidation},
		awsjson.ReasonTooLarge:         {Status: http.StatusRequestEntityTooLarge, Type: driver.ExValidation},
		reasonUnsupportedMedia:         {Status: http.StatusNotAcceptable, Type: driver.ExValidation},
	}})
}

// plainRefusal marks an error OpenSearch reports as a plain string, before it
// looks at the request. allow is the value of an Allow header.
type plainRefusal struct{ allow string }

func wrongMethod(r *http.Request, allowed []string) error {
	return cerrors.NewReasonf(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed,
		"Incorrect HTTP method for uri [%s] and method [%s], allowed: [%s]", r.URL.Path, r.Method, strings.Join(allowed, ", ")).
		WithDetails(plainRefusal{allow: strings.Join(allowed, ",")})
}

func unsupportedMedia(r *http.Request) error {
	return cerrors.NewReasonf(cerrors.Unimplemented, reasonUnsupportedMedia,
		"Content-Type header [%s] is not supported", r.Header.Get("Content-Type")).WithDetails(plainRefusal{})
}

// unreadableBody is the error of a body that cannot be read or is too large.
func unreadableBody(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return cerrors.NewReason(cerrors.InvalidArgument, awsjson.ReasonTooLarge, "Request size exceeded the limit of the domain").
			WithDetails(plainRefusal{})
	}

	return cerrors.NewReason(cerrors.InvalidArgument, reasonUnreadableBody, "failed to read the request body: "+err.Error()).
		WithDetails(plainRefusal{})
}

// writeDataErr writes err as a domain endpoint answers it: an error of the
// cluster has the OpenSearch error body, and one of the service in front of it
// only a message.
func writeDataErr(w http.ResponseWriter, r *http.Request, err error) {
	status := dataErrors().Resolve(err).Status

	if refusal, plain := cerrors.DetailOf[plainRefusal](err); plain {
		if refusal.allow != "" {
			w.Header().Set("Allow", refusal.allow)
		}

		wire.NoteError(w, cerrors.ReasonOf(err), cerrors.Message(err))
		writeReply(w, r, &reply{status: status, body: map[string]any{fieldError: cerrors.Message(err), fieldStatus: status}})

		return
	}

	if _, fromCluster := cerrors.DetailOf[driver.SearchFailure](err); fromCluster {
		wire.NoteError(w, cerrors.ReasonOf(err), cerrors.Message(err))
		writeReply(w, r, &reply{status: status, body: map[string]any{fieldError: errorObject(err), fieldStatus: status}})

		return
	}

	awsjson.WriteRESTMessage(w, dataErrors(), err)
}

// Keys of the OpenSearch error object.
const (
	errorType   = "type"
	errorReason = "reason"
)

// itemError is the status and the error object of a failed bulk item.
func itemError(err error) (status int, obj map[string]any) {
	obj = map[string]any{errorType: cerrors.ReasonOf(err), errorReason: cerrors.Message(err)}
	f, _ := cerrors.DetailOf[driver.SearchFailure](err)
	maps.Copy(obj, f.Meta)

	if f.Cause != nil {
		obj["caused_by"] = map[string]any{errorType: f.Cause.Type, errorReason: f.Cause.Reason}
	}

	return dataErrors().Resolve(err).Status, obj
}

// errorObject is the error object of a failed request, which names the root
// cause. An error of a shard is inside the one of the search phase.
func errorObject(err error) map[string]any {
	_, obj := itemError(err)
	root := maps.Clone(obj)
	delete(root, "caused_by")

	if f, _ := cerrors.DetailOf[driver.SearchFailure](err); f.Shard {
		obj = map[string]any{
			errorType: "search_phase_execution_exception", errorReason: "all shards failed", "phase": "query", "grouped": true,
			"failed_shards": []any{map[string]any{"shard": 0, nameIndex: f.ShardIndex, errorReason: obj}},
		}
	}

	obj["root_cause"] = []any{root}

	return obj
}

// writeStatus is the status of a document write.
func writeStatus(res *driver.WriteResult) int {
	switch res.Result {
	case driver.ResultCreated:
		return http.StatusCreated
	case driver.ResultNotFound:
		return http.StatusNotFound
	default:
		return http.StatusOK
	}
}

// foundStatus is the status of an answer that says whether something exists.
func foundStatus(found bool) int {
	if found {
		return http.StatusOK
	}

	return http.StatusNotFound
}

// healthStatus is the status of a cluster health answer.
func healthStatus(h *driver.ClusterHealth) int {
	if h.TimedOut {
		return http.StatusRequestTimeout
	}

	return http.StatusOK
}

// writeErr writes err as OpenSearch Service answers it.
func writeErr(w http.ResponseWriter, err error) {
	e, msg := errorTable().Resolve(err), cerrors.Message(err)
	awsjson.WriteRESTError(w, e, msg, errorBody{Type: e.Type, Message: msg})
}

func notFoundPath(w http.ResponseWriter, path string) {
	writeErr(w, cerrors.NewReason(cerrors.NotFound, awsjson.ReasonUnknownPath, "unsupported path: "+path))
}

func methodNotAllowed(w http.ResponseWriter) {
	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, awsjson.ReasonMethodNotAllowed, "method not allowed"))
}

// decodeJSON decodes the request body into v. An empty body is treated as an
// empty object (many OpenSearch ops carry all input in the path).
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		if err.Error() == "EOF" {
			return true
		}

		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))

		return false
	}

	return true
}

// writeJSON writes a 200 restJson1 success body.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	_ = json.NewEncoder(w).Encode(v)
}
