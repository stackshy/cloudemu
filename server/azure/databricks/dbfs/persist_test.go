package dbfs_test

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
	"github.com/databricks/databricks-sdk-go/service/files"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks/dbfs"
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

// TestHandlerStateRoundTrip checks that files, directories and open write
// streams survive ExportState and ImportState into a fresh handler: the
// real SDK reads the same answers back.
func TestHandlerStateRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := dbfs.New()
	w := clientFor(t, src)

	mustDo(t, w.Dbfs.Mkdirs(ctx, files.MkDirs{Path: "/d"}))
	mustDo(t, w.Dbfs.Put(ctx, files.Put{Path: "/d/f", Contents: base64.StdEncoding.EncodeToString([]byte("body")), Overwrite: true}))

	stream, err := w.Dbfs.Create(ctx, files.Create{Path: "/d/stream", Overwrite: true})
	mustDo(t, err)
	mustDo(t, w.Dbfs.AddBlock(ctx, files.AddBlock{Handle: stream.Handle, Data: base64.StdEncoding.EncodeToString([]byte("part1-"))}))

	reads := func(w *databricks.WorkspaceClient) []func() (any, error) {
		return []func() (any, error){
			func() (any, error) { return w.Dbfs.GetStatusByPath(ctx, "/d") },
			func() (any, error) { return w.Dbfs.GetStatusByPath(ctx, "/d/f") },
			func() (any, error) { return w.Dbfs.ReadFile(ctx, "/d/f") },
			func() (any, error) { return w.Dbfs.ListAll(ctx, files.ListDbfsRequest{Path: "/d"}) },
		}
	}

	before := readAll(t, reads(w))

	raw, err := src.ExportState(true)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := dbfs.New()
	if err := dst.ImportState(raw); err != nil {
		t.Fatalf("import: %v", err)
	}

	r := clientFor(t, dst)

	for i, got := range readAll(t, reads(r)) {
		if got != before[i] {
			t.Errorf("read %d after import = %s, want %s", i, got, before[i])
		}
	}

	// The open stream survives too and finishes on the new handler.
	mustDo(t, r.Dbfs.AddBlock(ctx, files.AddBlock{Handle: stream.Handle, Data: base64.StdEncoding.EncodeToString([]byte("part2"))}))
	mustDo(t, r.Dbfs.Close(ctx, files.Close{Handle: stream.Handle}))

	got, err := r.Dbfs.ReadFile(ctx, "/d/stream")
	if err != nil || string(got) != "part1-part2" {
		t.Fatalf("stream file after import = %q, %v", got, err)
	}

	next, err := r.Dbfs.Create(ctx, files.Create{Path: "/d/next", Overwrite: true})
	mustDo(t, err)

	if next.Handle == stream.Handle {
		t.Fatalf("a stream after import reused handle %d", next.Handle)
	}
}

// TestImportStateErrors checks a broken blob is an error and an empty one
// leaves a working handler.
func TestImportStateErrors(t *testing.T) {
	if err := dbfs.New().ImportState([]byte(`{`)); err == nil {
		t.Fatal("import of a broken blob succeeded, want an error")
	}

	h := dbfs.New()
	mustDo(t, h.ImportState([]byte(`{}`)))
	mustDo(t, clientFor(t, h).Dbfs.Mkdirs(context.Background(), files.MkDirs{Path: "/new"}))
}

// TestExportStateConcurrent exports while requests write, as the persist
// flusher does; run with -race.
func TestExportStateConcurrent(t *testing.T) {
	ctx := context.Background()
	h := dbfs.New()
	w := clientFor(t, h)

	var wg sync.WaitGroup

	for i := range 4 {
		wg.Go(func() {
			n := strconv.Itoa(i)
			if err := w.Dbfs.Put(ctx, files.Put{Path: "/f" + n, Contents: base64.StdEncoding.EncodeToString([]byte(n)), Overwrite: true}); err != nil {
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
// (--persist-metadata-only) keeps every file and directory but leaves the
// bytes out, as S3 leaves object bodies out, so the real SDK reads each file
// back empty.
func TestHandlerStateWithoutAssets(t *testing.T) {
	ctx := context.Background()
	src := dbfs.New()
	w := clientFor(t, src)

	mustDo(t, w.Dbfs.Mkdirs(ctx, files.MkDirs{Path: "/d"}))
	mustDo(t, w.Dbfs.Put(ctx, files.Put{Path: "/d/f", Contents: base64.StdEncoding.EncodeToString([]byte("body")), Overwrite: true}))

	raw, err := src.ExportState(false)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := dbfs.New()
	mustDo(t, dst.ImportState(raw))

	r := clientFor(t, dst)

	st, err := r.Dbfs.GetStatusByPath(ctx, "/d/f")
	if err != nil || st.IsDir || st.FileSize != 0 {
		t.Fatalf("file after a metadata-only import = %+v, %v; want an empty file", st, err)
	}

	if got, err := r.Dbfs.ReadFile(ctx, "/d/f"); err != nil || len(got) != 0 {
		t.Fatalf("read after a metadata-only import = %q, %v; want no bytes", got, err)
	}

	if dir, err := r.Dbfs.GetStatusByPath(ctx, "/d"); err != nil || !dir.IsDir {
		t.Fatalf("dir after a metadata-only import = %+v, %v", dir, err)
	}

	if got, err := w.Dbfs.ReadFile(ctx, "/d/f"); err != nil || string(got) != "body" {
		t.Fatalf("the source file after a metadata-only export = %q, %v; want it unchanged", got, err)
	}
}
