package lro_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	redis "google.golang.org/api/redis/v1"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const opName = "projects/p/locations/us/operations/op-1"

// widgetRenderer renders Result as a Widget and Detail as its metadata.
type widgetRenderer struct{}

func (widgetRenderer) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	if op.Type == "broken" {
		return nil, nil, cerrors.New(cerrors.Internal, "broken result")
	}

	return op.Result, op.Detail, nil
}

func recordOp(t *testing.T, rec opdriver.Recorder, s opdriver.Start) {
	t.Helper()

	s.Name, s.Kind, s.Parent = opName, opdriver.KindLRO, "projects/p/locations/us"
	if _, err := rec.Record(s); err != nil {
		t.Fatal(err)
	}
}

func TestRecordedOperationIsRenderedByItsService(t *testing.T) {
	result, detail := json.RawMessage(`{"@type":"t/Widget"}`), json.RawMessage(`{"@type":"t/Meta"}`)

	for _, tc := range []struct {
		name  string
		start opdriver.Start
		code  int
		want  string
	}{
		{
			"typed", opdriver.Start{Service: "widgets", Result: result, Detail: detail}, http.StatusOK,
			`{"done":true,"metadata":{"@type":"t/Meta"},"name":"` + opName + `","response":{"@type":"t/Widget"},"status":"DONE"}`,
		},
		{"bare", opdriver.Start{Service: "other"}, http.StatusOK, `{"done":true,"name":"` + opName + `","status":"DONE"}`},
		{"no renderer", opdriver.Start{Service: "other", Result: result}, http.StatusInternalServerError, "no result renderer"},
		{"render error", opdriver.Start{Service: "widgets", Type: "broken"}, http.StatusInternalServerError, "broken result"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := operations.New(config.RealClock{}, operations.Limits{})
			recordOp(t, ops, tc.start)

			h := lro.New(ops, map[string]gcprest.ResultRenderer{"widgets": widgetRenderer{}})
			if code, body := get(t, h, opPath); code != tc.code || !strings.Contains(body, tc.want) {
				t.Errorf("%d %s, want %d %s", code, body, tc.code, tc.want)
			}
		})
	}
}

// TestRecordsBeforeRegistry: a name with a record is answered from it, any
// other name from the registry, and a name neither has is 404 on every verb.
func TestRecordsBeforeRegistry(t *testing.T) {
	ops := operations.New(config.RealClock{}, operations.Limits{})
	reg := lro.NewRegistry()
	h := lro.New(ops, nil)

	verbs := []struct{ method, path string }{
		{http.MethodGet, opPath}, {http.MethodPost, cancelPath}, {http.MethodDelete, opPath},
	}

	for _, wired := range []bool{false, true} {
		if wired {
			h.SetOperationRegistry(reg)
		}

		for _, v := range verbs {
			if code, body := do(t, h, v.method, v.path); code != http.StatusNotFound {
				t.Errorf("registry %v: %s of an unknown name = %d %s, want 404", wired, v.method, code, body)
			}
		}
	}

	reg.Register(opName, map[string]any{"from": "registry"})

	if _, body := get(t, h, opPath); !strings.Contains(body, `"from":"registry"`) {
		t.Errorf("no record: %s, want the registered operation", body)
	}

	recordOp(t, ops, opdriver.Start{Service: "widgets"})

	if _, body := get(t, h, opPath); strings.Contains(body, "registry") {
		t.Errorf("record: %s, want the record", body)
	}
}

// failingOps is an Operations whose calls fail like a call an injector stops.
type failingOps struct{ opdriver.Operations }

func (failingOps) GetOperation(context.Context, string) (*opdriver.Operation, error) {
	return nil, cerrors.New(cerrors.FailedPrecondition, "injected")
}

// TestRecordReadErrorIsAnswered: a read that fails is that error, not a 404.
func TestRecordReadErrorIsAnswered(t *testing.T) {
	if code, body := get(t, lro.New(failingOps{}, nil), opPath); code != http.StatusConflict || !strings.Contains(body, "injected") {
		t.Errorf("%d %s, want the read's error", code, body)
	}
}

// TestRecordedOperationSDK polls, cancels and deletes a provider's record
// with a real client through the assembled server, after a restore.
func TestRecordedOperationSDK(t *testing.T) {
	ctx := t.Context()

	before := gcp.New()
	recordOp(t, before.Operations, opdriver.Start{Service: "redis"})

	seg, err := snapshottest.Take(ctx, before.Operations, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	p := gcp.New()
	if err := p.Operations.Restore(ctx, seg); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := redis.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	client := svc.Projects.Locations.Operations

	op, err := client.Get(opName).Do()
	if err != nil || !op.Done || op.Name != opName || op.Error != nil {
		t.Fatalf("Get = %+v, %v, want the done operation", op, err)
	}

	if _, err := client.Cancel(opName).Do(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	if op, err = client.Get(opName).Do(); err != nil || op.Error == nil || op.Error.Code != 1 {
		t.Fatalf("Get after Cancel = %+v, %v, want error code 1", op, err)
	}

	if _, err := client.Delete(opName).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	var apiErr *googleapi.Error
	if _, err := client.Get(opName).Do(); !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		t.Fatalf("Get after Delete: %v, want 404", err)
	}
}
