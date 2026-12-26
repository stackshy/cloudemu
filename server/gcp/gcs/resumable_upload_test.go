package gcs_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"cloud.google.com/go/storage"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestResumableAfterRestore restores the provider into a fresh one between two
// chunks of a storage.Writer, the way a --persist restart does. The writer goes
// on, and the object has all the bytes and what the upload started with.
func TestResumableAfterRestore(t *testing.T) {
	const chunk = 256 * 1024

	ctx := context.Background()
	src := cloudemu.NewGCP(config.WithGCPProjects("p1", e2eProject))

	// The address stays the same over the restore, as it does for serve.
	var backend atomic.Pointer[http.Handler]

	serve := func(p *gcpprovider.Provider) {
		h := http.Handler(gcpserver.New(gcpserver.Drivers{Storage: p.GCS}))
		backend.Store(&h)
	}
	serve(src)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*backend.Load()).ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	c, err := storage.NewClient(ctx, sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	obj := mustCreateBucket(t, ctx, c, "kept").Object("big")
	data := bytes.Repeat([]byte("resume!"), 100_000) // three chunks

	sent := make(chan int64, 8)
	w := obj.If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	w.ChunkSize, w.ContentType, w.Metadata = chunk, "text/plain", map[string]string{"owner": "rt"}
	w.ProgressFunc = func(n int64) { sent <- n }

	// One byte past the chunk makes the writer send the first one.
	if _, err := w.Write(data[:chunk+1]); err != nil {
		t.Fatalf("write the first chunk: %v", err)
	}

	if n := <-sent; n != chunk {
		t.Fatalf("%d bytes sent before the restore, want %d", n, chunk)
	}

	serve(restoredGCP(t, src, persist.Options{IncludeBodies: true}))

	if _, err := w.Write(data[chunk+1:]); err != nil {
		t.Fatalf("write after the restore: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close after the restore: %v", err)
	}

	rd, err := obj.NewReader(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer rd.Close()

	got, err := io.ReadAll(rd)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, data) {
		t.Errorf("object holds %d bytes that differ from the %d sent", len(got), len(data))
	}

	attrs, err := obj.Attrs(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if attrs.ContentType != "text/plain" || attrs.Metadata["owner"] != "rt" {
		t.Errorf("object has type %q, metadata %v", attrs.ContentType, attrs.Metadata)
	}
}
