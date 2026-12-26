package lro_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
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
	if !h.Matches(r) {
		t.Fatalf("handler does not match %s %s", method, path)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w.Code, w.Body.String()
}

// TestUnknownOperationIs404: a name nobody made is NOT_FOUND on every verb, with
// and without a registry, never a done operation or an empty success.
func TestUnknownOperationIs404(t *testing.T) {
	for name, h := range map[string]*lro.Handler{
		"registry":    lro.New(operations.New(config.RealClock{}, operations.Limits{}), nil),
		"no registry": lro.New(nil, nil),
	} {
		for _, v := range []struct{ method, path string }{
			{http.MethodGet, opPath}, {http.MethodPost, cancelPath}, {http.MethodDelete, opPath},
		} {
			if code, body := do(t, h, v.method, v.path); code != http.StatusNotFound || !strings.Contains(body, opName+" not found") {
				t.Errorf("%s: %s = %d %s, want 404", name, v.method, code, body)
			}
		}
	}
}

// TestCancelMarksCanceled: a cancel succeeds and a later Get reports the error
// and no response.
func TestCancelMarksCanceled(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	recordOp(t, ops, opdriver.Start{Service: "widgets", Result: json.RawMessage(`{"ok":true}`)})

	h := lro.New(ops, map[string]gcprest.ResultRenderer{"widgets": widgetRenderer{}})

	if code, body := do(t, h, http.MethodPost, cancelPath); code != http.StatusOK || strings.TrimSpace(body) != "{}" {
		t.Fatalf("cancel = %d %s, want 200 and no fields", code, body)
	}

	code, body := get(t, h, opPath)
	if code != http.StatusOK || !strings.Contains(body, `"done":true`) || !strings.Contains(body, `"error"`) || strings.Contains(body, `"response"`) {
		t.Fatalf("get = %d %s, want done with an error and no response", code, body)
	}
}

// TestDeleteRemovesOperation: a deleted operation is gone.
func TestDeleteRemovesOperation(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	recordOp(t, ops, opdriver.Start{Service: "widgets"})

	h := lro.New(ops, nil)

	if code, body := do(t, h, http.MethodDelete, opPath); code != http.StatusOK {
		t.Fatalf("delete = %d %s, want 200", code, body)
	}

	if code, body := get(t, h, opPath); code != http.StatusNotFound {
		t.Fatalf("get after delete = %d %s, want 404", code, body)
	}
}

// TestConcurrentPolls polls while operations are recorded.
func TestConcurrentPolls(t *testing.T) {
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
