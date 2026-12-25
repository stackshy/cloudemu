package pipelines_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	dbpipelines "github.com/databricks/databricks-sdk-go/service/pipelines"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/pipelines"
)

// clientFor serves h and returns a real Databricks SDK client for it.
func clientFor(t *testing.T, h server.Handler) *databricks.WorkspaceClient {
	t.Helper()

	ts := httptest.NewServer(server.MustNew(server.Gates{Cloud: "azure"}, h))
	t.Cleanup(ts.Close)

	w, err := databricks.NewWorkspaceClient(&databricks.Config{Host: ts.URL, Token: "x", Credentials: config.PatCredentials{}})
	if err != nil {
		t.Fatalf("new workspace client: %v", err)
	}

	return w
}

// readAll runs every read and returns each answer as JSON.
func readAll(t *testing.T, reads []func() (any, error)) []string {
	t.Helper()

	out := make([]string, 0, len(reads))

	for i, rd := range reads {
		v, err := rd()
		if err != nil {
			t.Fatalf("read %d: %v", i, err)
		}

		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("encode read %d: %v", i, err)
		}

		out = append(out, string(b))
	}

	return out
}

// mustDo fails the test on err.
func mustDo(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

// TestHandlerStateRoundTrip checks that pipelines with their updates and
// id counters survive ExportState and ImportState into a fresh handler:
// the real SDK reads the same answers back.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := pipelines.New()
	w := clientFor(t, src)

	p, err := w.Pipelines.Create(ctx, dbpipelines.CreatePipeline{Name: "p", Storage: "/mnt/p", Target: "db", Continuous: true})
	mustDo(t, err)

	upd, err := w.Pipelines.StartUpdate(ctx, dbpipelines.StartUpdate{PipelineId: p.PipelineId})
	mustDo(t, err)

	reads := func(w *databricks.WorkspaceClient) []func() (any, error) {
		return []func() (any, error){
			func() (any, error) { return w.Pipelines.GetByPipelineId(ctx, p.PipelineId) },
			func() (any, error) { return w.Pipelines.ListPipelinesAll(ctx, dbpipelines.ListPipelinesRequest{}) },
		}
	}

	before := readAll(t, reads(w))

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := pipelines.New()
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := clientFor(t, dst)

	for i, got := range readAll(t, reads(r)) {
		if got != before[i] {
			t.Errorf("read %d after import = %s, want %s", i, got, before[i])
		}
	}

	next, err := r.Pipelines.Create(ctx, dbpipelines.CreatePipeline{Name: "next"})
	mustDo(t, err)

	if next.PipelineId == p.PipelineId {
		t.Fatalf("a pipeline after import reused id %s", next.PipelineId)
	}

	nextUpd, err := r.Pipelines.StartUpdate(ctx, dbpipelines.StartUpdate{PipelineId: next.PipelineId})
	mustDo(t, err)

	if nextUpd.UpdateId == upd.UpdateId {
		t.Fatalf("an update after import reused id %s", nextUpd.UpdateId)
	}
}

// TestImportStateErrors checks a broken blob is an error and an empty one
// leaves a working handler.
func TestImportStateErrors(t *testing.T) {
	if err := pipelines.New().ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}

	h := pipelines.New()
	mustDo(t, h.ImportState([]byte(`{}`)))

	_, err := clientFor(t, h).Pipelines.Create(context.Background(), dbpipelines.CreatePipeline{Name: "new"})
	mustDo(t, err)
}

// TestExportStateConcurrent exports while requests write, as the persist
// flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := pipelines.New()
	w := clientFor(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if _, err := w.Pipelines.Create(ctx, dbpipelines.CreatePipeline{Name: "p" + n}); err != nil {
				t.Error(err)
			}
		})

		wg.Go(func() {
			if _, err := h.ExportState(true); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()
}
