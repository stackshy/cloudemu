package memorystore

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcpenum"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

type upgradeRequest struct {
	RedisVersion string `json:"redisVersion"`
}

type failoverRequest struct {
	DataProtectionMode string `json:"dataProtectionMode"`
}

type rescheduleRequest struct {
	RescheduleType string `json:"rescheduleType"`
	ScheduleTime   string `json:"scheduleTime"`
}

type gcsLocation struct {
	URI string `json:"uri"`
}

type exportRequest struct {
	OutputConfig struct {
		GCSDestination gcsLocation `json:"gcsDestination"`
	} `json:"outputConfig"`
}

type importRequest struct {
	InputConfig struct {
		GCSSource gcsLocation `json:"gcsSource"`
	} `json:"inputConfig"`
}

// authStringResponse mirrors redis/v1 InstanceAuthString.
type authStringResponse struct {
	AuthString string `json:"authString,omitempty"`
}

// instanceVerb decodes a verb's request body and runs it against the backend.
type instanceVerb func(ctx context.Context, ops cachedriver.RedisInstanceOps, name string) (*cachedriver.CacheInfo, error)

// serveInstanceVerb handles the custom instance methods and authString.
func (h *Handler) serveInstanceVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	ops, ok := h.cache.(cachedriver.RedisInstanceOps)

	wantMethod := http.MethodPost
	if rt.verb == authStringSeg {
		wantMethod = http.MethodGet
	}

	if !ok || r.Method != wantMethod {
		writeUnsupported(w)
		return
	}

	if _, found := h.lookup(w, r, rt); !found {
		return
	}

	if rt.verb == authStringSeg {
		auth, err := ops.AuthString(r.Context(), rt.fullName())
		if err != nil {
			writeError(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, authStringResponse{AuthString: auth})

		return
	}

	run, ok := decodeVerb(w, r, rt.verb)
	if !ok {
		return
	}

	updated, err := run(r.Context(), ops, rt.fullName())
	if err != nil {
		writeError(w, err)
		return
	}

	writeInstanceOperation(w, r, toInstanceJSON(rt.project, rt.location, rt.name, updated))
}

// decodeVerb reads the request body of a custom method. It writes the error
// response itself when the body does not decode.
func decodeVerb(w http.ResponseWriter, r *http.Request, verb string) (instanceVerb, bool) {
	// An empty body is an empty request message: the provider checks what the
	// verb needs.
	emptyBodyAsObject(r)

	switch verb {
	case upgradeVerb:
		var req upgradeRequest

		ok := gcprest.DecodeJSON(w, r, &req)

		return func(ctx context.Context, ops cachedriver.RedisInstanceOps, name string) (*cachedriver.CacheInfo, error) {
			return ops.UpgradeRedisVersion(ctx, name, req.RedisVersion)
		}, ok
	case failoverVerb:
		var req failoverRequest

		ok := gcpenum.DecodeJSON(w, r, &req, failoverEnums)

		return func(ctx context.Context, ops cachedriver.RedisInstanceOps, name string) (*cachedriver.CacheInfo, error) {
			return ops.FailoverCache(ctx, name, req.DataProtectionMode)
		}, ok
	case rescheduleVerb:
		var req rescheduleRequest

		ok := gcpenum.DecodeJSON(w, r, &req, rescheduleEnums)

		return func(ctx context.Context, ops cachedriver.RedisInstanceOps, name string) (*cachedriver.CacheInfo, error) {
			return ops.RescheduleMaintenance(ctx, name, req.RescheduleType, req.ScheduleTime)
		}, ok
	case exportVerb:
		var req exportRequest

		ok := gcprest.DecodeJSON(w, r, &req)

		return func(ctx context.Context, ops cachedriver.RedisInstanceOps, name string) (*cachedriver.CacheInfo, error) {
			return ops.ExportCache(ctx, name, req.OutputConfig.GCSDestination.URI)
		}, ok
	default:
		var req importRequest

		ok := gcprest.DecodeJSON(w, r, &req)

		return func(ctx context.Context, ops cachedriver.RedisInstanceOps, name string) (*cachedriver.CacheInfo, error) {
			return ops.ImportCache(ctx, name, req.InputConfig.GCSSource.URI)
		}, ok
	}
}

// emptyBodyAsObject gives a request without a body the empty JSON object. A body
// that cannot be read is left for the decoder to report.
func emptyBodyAsObject(r *http.Request) {
	in := bufio.NewReader(r.Body)
	if _, err := in.Peek(1); errors.Is(err, io.EOF) {
		r.Body = io.NopCloser(strings.NewReader("{}"))
		return
	}

	r.Body = io.NopCloser(in)
}
