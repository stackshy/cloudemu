package lro_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const opPath = "/v1/projects/p/locations/us/operations/op-1"
const cancelPath = opPath + ":cancel"

func get(t *testing.T, h *lro.Handler, path string) (int, string) {
	t.Helper()
	return do(t, h, http.MethodGet, path)
}

func do(t *testing.T, h *lro.Handler, method, path string) (int, string) {
	t.Helper()

	r := httptest.NewRequest(method, path, nil)
	if !servetest.Claims(h, r) {
		t.Fatalf("handler does not match %s %s", method, path)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w.Code, w.Body.String()
}

// assertUnknown: a name nobody made is NOT_FOUND, with and without a registry,
// never a done operation or an empty success.
func assertUnknown(t *testing.T, method, path string) {
	t.Helper()

	for name, h := range map[string]*lro.Handler{
		"registry":    lro.New(operations.New(config.RealClock{}, operations.Limits{}), nil),
		"no registry": lro.New(nil, nil),
	} {
		if code, body := do(t, h, method, path); code != http.StatusNotFound || !strings.Contains(body, opName+" not found") {
			t.Errorf("%s: %s = %d %s, want 404", name, method, code, body)
		}
	}
}

func TestUnknownOperationIs404(t *testing.T) { assertUnknown(t, http.MethodGet, opPath) }

func TestUnknownOperationCancelIs404(t *testing.T) { assertUnknown(t, http.MethodPost, cancelPath) }

func TestUnknownOperationDeleteIs404(t *testing.T) { assertUnknown(t, http.MethodDelete, opPath) }

// TestRegisteredOperationReturnsResponse: a recorded operation is done and
// carries its typed response.
func TestRegisteredOperationReturnsResponse(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	recordOp(t, ops, opdriver.Start{Service: "widgets", Result: json.RawMessage(`{"name":"widget-1","state":"READY"}`)})

	code, body := get(t, lro.New(ops, map[string]gcprest.ResultRenderer{"widgets": widgetRenderer{}}), opPath)
	if code != http.StatusOK {
		t.Fatalf("code=%d body=%s (want 200)", code, body)
	}

	for _, want := range []string{`"done":true`, `"response"`, "widget-1", "READY"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body %s missing %q", body, want)
		}
	}
}

// TestRegisteredOperationReplaysMetadata: an operation recorded with metadata
// replays it beside the response; one recorded without has none.
func TestRegisteredOperationReplaysMetadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   opdriver.Start
		want string
	}{
		{
			name: "with", want: `"metadata":{"@type":"t/OperationMetadata","verb":"create"}`,
			op: opdriver.Start{
				Service: "widgets", Result: json.RawMessage(`{"@type":"t/Resource"}`),
				Detail: json.RawMessage(`{"@type":"t/OperationMetadata","verb":"create"}`),
			},
		},
		{name: "without", op: opdriver.Start{Service: "widgets", Result: json.RawMessage(`{"@type":"t/Resource"}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := operations.New(config.RealClock{}, operations.Limits{})
			recordOp(t, ops, tc.op)

			code, body := get(t, lro.New(ops, map[string]gcprest.ResultRenderer{"widgets": widgetRenderer{}}), opPath)
			if code != http.StatusOK || !strings.Contains(body, `"response":{"@type":"t/Resource"}`) || !strings.Contains(body, tc.want) {
				t.Fatalf("%d %s, want the response and %s", code, body, tc.want)
			}

			if tc.want == "" && strings.Contains(body, "metadata") {
				t.Fatalf("metadata nobody recorded: %s", body)
			}
		})
	}
}

// TestServeGet: a poll replays the typed response of a recorded operation and
// is 404 for a name that was never recorded, or any name without a registry.
func TestServeGet(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	recordOp(t, ops, opdriver.Start{Service: "widgets", Result: json.RawMessage(`{"@type":"t/Resource"}`)})

	renderers := map[string]gcprest.ResultRenderer{"widgets": widgetRenderer{}}

	for _, tt := range []struct {
		name     string
		h        *lro.Handler
		path     string
		wantCode int
		wantBody string
	}{
		{"known", lro.New(ops, renderers), opPath, http.StatusOK, `"response":{"@type":"t/Resource"}`},
		{"unknown", lro.New(ops, renderers), opPath + "-nope", http.StatusNotFound, "not found"},
		{"nil registry", lro.New(nil, renderers), opPath, http.StatusNotFound, "not found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if code, body := get(t, tt.h, tt.path); code != tt.wantCode || !strings.Contains(body, tt.wantBody) {
				t.Fatalf("GET %s = %d %s, want %d containing %s", tt.path, code, body, tt.wantCode, tt.wantBody)
			}
		})
	}
}

// TestCancelFinishedOperationKeepsResult: Cancel on a finished operation is
// accepted, and the operation keeps its response and gets no error, because it
// completed before the cancel arrived.
func TestCancelFinishedOperationKeepsResult(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	recordOp(t, ops, opdriver.Start{Service: "widgets", Result: json.RawMessage(`{"ok":true}`)})

	h := lro.New(ops, map[string]gcprest.ResultRenderer{"widgets": widgetRenderer{}})

	if code, body := do(t, h, http.MethodPost, cancelPath); code != http.StatusOK || strings.TrimSpace(body) != "{}" {
		t.Fatalf("cancel = %d %s, want 200 and no fields", code, body)
	}

	code, body := get(t, h, opPath)
	if code != http.StatusOK || !strings.Contains(body, `"done":true`) || !strings.Contains(body, `"response":{"ok":true}`) || strings.Contains(body, `"error"`) {
		t.Fatalf("get = %d %s, want done with its response and no error", code, body)
	}
}

// TestCancelRegisteredOperationMarksCanceled: Cancel on a pending operation
// succeeds and a later Get reports the error and no response.
func TestCancelRegisteredOperationMarksCanceled(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	ops := operations.New(config.NewFakeClock(now), operations.Limits{})
	recordOp(t, ops, opdriver.Start{
		Service:      "widgets",
		Result:       json.RawMessage(`{"ok":true}`),
		PendingUntil: now.Add(time.Minute),
	})

	h := lro.New(ops, map[string]gcprest.ResultRenderer{"widgets": widgetRenderer{}})

	if code, body := do(t, h, http.MethodPost, cancelPath); code != http.StatusOK || strings.TrimSpace(body) != "{}" {
		t.Fatalf("cancel = %d %s, want 200 and no fields", code, body)
	}

	code, body := get(t, h, opPath)
	if code != http.StatusOK || !strings.Contains(body, `"done":true`) || !strings.Contains(body, `"error"`) || strings.Contains(body, `"response"`) {
		t.Fatalf("get = %d %s, want done with an error and no response", code, body)
	}
}

// TestDeleteRegisteredOperationRemovesIt: a deleted operation is gone.
func TestDeleteRegisteredOperationRemovesIt(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	recordOp(t, ops, opdriver.Start{Service: "widgets"})

	// Delete must not depend on a separate Get that could see a different owner.
	h := lro.New(failingOps{ops}, nil)

	if code, body := do(t, h, http.MethodDelete, opPath); code != http.StatusOK {
		t.Fatalf("delete = %d %s, want 200", code, body)
	}

	if code, body := get(t, lro.New(ops, nil), opPath); code != http.StatusNotFound {
		t.Fatalf("get after delete = %d %s, want 404", code, body)
	}
}

type restrictedRenderer struct {
	widgetRenderer
	missing lro.Missing
}

func (r restrictedRenderer) MissingMethods() lro.Missing { return r.missing }

// TestMissingOperationMethodsReturn404: a service whose renderer declares
// NoCancel or NoDelete answers 404 Method not found. and keeps the operation.
func TestMissingOperationMethodsReturn404(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	recordOp(t, ops, opdriver.Start{Service: "widgets", Result: json.RawMessage(`{"ok":true}`)})

	h := lro.New(ops, map[string]gcprest.ResultRenderer{
		"widgets": restrictedRenderer{missing: lro.NoCancel | lro.NoDelete},
	})

	for verb, req := range map[string][2]string{
		"cancel": {http.MethodPost, cancelPath},
		"delete": {http.MethodDelete, opPath},
	} {
		code, body := do(t, h, req[0], req[1])
		if code != http.StatusNotFound || !strings.Contains(body, `"message":"Method not found."`) {
			t.Errorf("%s = %d %s, want 404 Method not found.", verb, code, body)
		}
	}

	if code, body := get(t, h, opPath); code != http.StatusOK || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("get after refused cancel/delete = %d %s, want 200 with response", code, body)
	}
}

// TestRegistryConcurrentAccess polls while operations are recorded.
func TestRegistryConcurrentAccess(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	h := lro.New(ops, nil)

	var wg sync.WaitGroup

	for i := range 50 {
		wg.Go(func() {
			if _, err := ops.Record(opdriver.Start{Name: opName + strconv.Itoa(i), Kind: opdriver.KindLRO, Service: "widgets"}); err != nil {
				t.Error(err)
			}
		})

		wg.Go(func() {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, opPath+strconv.Itoa(i), http.NoBody))
		})
	}

	wg.Wait()
}
