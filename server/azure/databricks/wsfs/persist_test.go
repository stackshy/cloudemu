package wsfs_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"encoding/base64"
	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/config"
	"github.com/databricks/databricks-sdk-go/service/workspace"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/wsfs"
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

// TestHandlerStateRoundTrip checks that workspace directories and
// notebooks with their object ids survive ExportState and ImportState
// into a fresh handler: the real SDK reads the same answers back.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := wsfs.New()
	w := clientFor(t, src)

	mustDo(t, w.Workspace.MkdirsByPath(ctx, "/Users/a"))
	mustDo(t, w.Workspace.Import(ctx, workspace.Import{
		Path: "/Users/a/nb", Content: base64.StdEncoding.EncodeToString([]byte("print(1)")),
		Format: workspace.ImportFormatSource, Language: workspace.LanguagePython, Overwrite: true,
	}))

	nb, err := w.Workspace.GetStatusByPath(ctx, "/Users/a/nb")
	mustDo(t, err)

	reads := func(w *databricks.WorkspaceClient) []func() (any, error) {
		return []func() (any, error){
			func() (any, error) { return w.Workspace.GetStatusByPath(ctx, "/Users/a") },
			func() (any, error) { return w.Workspace.GetStatusByPath(ctx, "/Users/a/nb") },
			func() (any, error) {
				return w.Workspace.Export(ctx, workspace.ExportRequest{Path: "/Users/a/nb", Format: workspace.ExportFormatSource})
			},
			func() (any, error) { return w.Workspace.ListAll(ctx, workspace.ListWorkspaceRequest{Path: "/Users/a"}) },
		}
	}

	before := readAll(t, reads(w))

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := wsfs.New()
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := clientFor(t, dst)

	for i, got := range readAll(t, reads(r)) {
		if got != before[i] {
			t.Errorf("read %d after import = %s, want %s", i, got, before[i])
		}
	}

	mustDo(t, r.Workspace.MkdirsByPath(ctx, "/Users/b"))

	next, err := r.Workspace.GetStatusByPath(ctx, "/Users/b")
	mustDo(t, err)

	if next.ObjectId <= nb.ObjectId {
		t.Fatalf("an object after import got id %d, want more than %d", next.ObjectId, nb.ObjectId)
	}
}

// TestImportStateErrors checks a broken blob is an error and an empty one
// leaves a working handler.
func TestImportStateErrors(t *testing.T) {
	if err := wsfs.New().ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}

	h := wsfs.New()
	mustDo(t, h.ImportState([]byte(`{}`)))

	ctx := context.Background()
	w := clientFor(t, h)
	mustDo(t, w.Workspace.MkdirsByPath(ctx, "/Users/new"))

	root, err := w.Workspace.GetStatusByPath(ctx, "/")
	mustDo(t, err)

	dir, err := w.Workspace.GetStatusByPath(ctx, "/Users/new")
	mustDo(t, err)

	if dir.ObjectId == root.ObjectId {
		t.Fatalf("a directory took the root's id %d", root.ObjectId)
	}
}

// TestExportStateConcurrent exports while requests write, as the persist
// flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := wsfs.New()
	w := clientFor(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if err := w.Workspace.MkdirsByPath(ctx, "/Users/u"+n); err != nil {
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

// TestHandlerStateWithoutAssets: a metadata-only export
// (--persist-metadata-only) keeps every object with its path, type and id but
// leaves the content out, so the real SDK exports the notebook empty.
func TestHandlerStateWithoutAssets(t *testing.T) {
	ctx := context.Background()
	src := wsfs.New()
	w := clientFor(t, src)

	mustDo(t, w.Workspace.MkdirsByPath(ctx, "/Users/a"))
	mustDo(t, w.Workspace.Import(ctx, workspace.Import{
		Path: "/Users/a/nb", Content: base64.StdEncoding.EncodeToString([]byte("print(1)")),
		Format: workspace.ImportFormatSource, Language: workspace.LanguagePython, Overwrite: true,
	}))

	nb, err := w.Workspace.GetStatusByPath(ctx, "/Users/a/nb")
	mustDo(t, err)

	raw, err := src.ExportState(false)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := wsfs.New()
	mustDo(t, dst.ImportState(raw))

	r := clientFor(t, dst)

	got, err := r.Workspace.GetStatusByPath(ctx, "/Users/a/nb")
	if err != nil || got.ObjectId != nb.ObjectId || got.ObjectType != workspace.ObjectTypeNotebook {
		t.Fatalf("notebook after a metadata-only import = %+v, %v; want id %d", got, err, nb.ObjectId)
	}

	export := func(w *databricks.WorkspaceClient) string {
		out, err := w.Workspace.Export(ctx, workspace.ExportRequest{Path: "/Users/a/nb", Format: workspace.ExportFormatSource})
		mustDo(t, err)

		return out.Content
	}

	if c := export(r); c != "" {
		t.Fatalf("notebook content after a metadata-only import = %q, want none", c)
	}

	if c := export(w); c != base64.StdEncoding.EncodeToString([]byte("print(1)")) {
		t.Fatalf("the source notebook after a metadata-only export = %q, want it unchanged", c)
	}
}
