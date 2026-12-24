package gcs_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// Objects whose names contain a compose/rewriteTo/copyTo segment are ordinary
// objects, not verbs, when the name arrives percent-encoded as one path segment.
func TestGCSObjectNamesContainingVerbSegments(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("verb-bucket")

	for _, name := range []string{"a/compose/b", "x/rewriteTo/y", "p/copyTo/q", "ends/compose"} {
		g.upload("verb-bucket", name, "body-"+name)

		escaped := strings.ReplaceAll(name, "/", "%2F")

		status, _, meta := g.do(http.MethodGet, "/storage/v1/b/verb-bucket/o/"+escaped, "")
		if status != http.StatusOK || !strings.Contains(meta, `"name":"`+name+`"`) {
			t.Errorf("GET metadata %q: %d %s", name, status, meta)
		}

		status, _, body := g.do(http.MethodGet, "/storage/v1/b/verb-bucket/o/"+escaped+"?alt=media", "")
		if status != http.StatusOK || body != "body-"+name {
			t.Errorf("download %q: %d %q", name, status, body)
		}

		status, _, _ = g.do(http.MethodPatch, "/storage/v1/b/verb-bucket/o/"+escaped, `{"metadata":{"k":"v"}}`)
		if status != http.StatusOK {
			t.Errorf("PATCH %q: %d", name, status)
		}

		status, _, _ = g.do(http.MethodDelete, "/storage/v1/b/verb-bucket/o/"+escaped, "")
		if status != http.StatusNoContent {
			t.Errorf("DELETE %q: %d", name, status)
		}
	}
}

func TestGCSVerbsStillWorkWithVerbLikeObjectNames(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("verb2-bucket")
	g.upload("verb2-bucket", "a/compose/b", "one")
	g.upload("verb2-bucket", "src", "two")

	status, _, body := g.do(http.MethodPost, "/storage/v1/b/verb2-bucket/o/dst%2Fcompose%2Fobj/compose",
		`{"sourceObjects":[{"name":"a/compose/b"},{"name":"src"}],"destination":{"contentType":"text/plain"}}`)
	if status != http.StatusOK || !strings.Contains(body, `"name":"dst/compose/obj"`) {
		t.Fatalf("compose: %d %s", status, body)
	}

	_, _, data := g.do(http.MethodGet, "/storage/v1/b/verb2-bucket/o/dst%2Fcompose%2Fobj?alt=media", "")
	if data != "onetwo" {
		t.Errorf("composed data = %q", data)
	}

	status, _, body = g.do(http.MethodPost,
		"/storage/v1/b/verb2-bucket/o/a%2Fcompose%2Fb/rewriteTo/b/verb2-bucket/o/copy%2FrewriteTo%2Fof", `{}`)
	if status != http.StatusOK || !strings.Contains(body, `"kind":"storage#rewriteResponse"`) ||
		!strings.Contains(body, `"name":"copy/rewriteTo/of"`) {
		t.Fatalf("rewriteTo: %d %s", status, body)
	}

	status, _, body = g.do(http.MethodPost, "/storage/v1/b/verb2-bucket/o/src/copyTo/b/verb2-bucket/o/src2", `{}`)
	if status != http.StatusOK || strings.Contains(body, "rewriteResponse") || !strings.Contains(body, `"name":"src2"`) {
		t.Fatalf("copyTo: %d %s", status, body)
	}
}

// The SDK sends names containing verb segments the way real clients do.
func TestGCSSDKObjectNamedCompose(t *testing.T) {
	g := newRawGCS(t)
	ctx := t.Context()
	bkt := g.client.Bucket("sdk-verb")

	if err := bkt.Create(ctx, e2eProject, nil); err != nil {
		t.Fatal(err)
	}

	obj := bkt.Object("dir/compose/file.txt")

	w := obj.NewWriter(ctx)
	_, _ = w.Write([]byte("payload"))

	if err := w.Close(); err != nil {
		t.Fatalf("write: %v", err)
	}

	r, err := obj.NewReader(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	got, _ := io.ReadAll(r)
	_ = r.Close()

	if string(got) != "payload" {
		t.Errorf("read = %q", got)
	}

	if _, err = obj.Attrs(ctx); err != nil {
		t.Errorf("attrs: %v", err)
	}

	if err = obj.Delete(ctx); err != nil {
		t.Errorf("delete: %v", err)
	}
}
