package gcs_test

import (
	"crypto/md5" //nolint:gosec // GCS md5Hash is a content digest
	"encoding/base64"
	"hash/crc32"
	"net/http"
	"strings"
	"testing"
)

func TestGCSDownloadSendsObjectHeaders(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("hdr-bucket")
	g.upload("hdr-bucket", "obj.txt", "hello")

	sum := md5.Sum([]byte("hello")) //nolint:gosec // test digest
	crc := crc32.Checksum([]byte("hello"), crc32.MakeTable(crc32.Castagnoli))
	crcBytes := []byte{byte(crc >> 24), byte(crc >> 16), byte(crc >> 8), byte(crc)}
	wantHash := "crc32c=" + base64.StdEncoding.EncodeToString(crcBytes) + ",md5=" + base64.StdEncoding.EncodeToString(sum[:])

	for _, path := range []string{
		"/storage/v1/b/hdr-bucket/o/obj.txt?alt=media",
		"/hdr-bucket/obj.txt",
	} {
		status, hdr, body := g.do(http.MethodGet, path, "")
		if status != http.StatusOK || body != "hello" {
			t.Fatalf("%s: %d %q", path, status, body)
		}

		checks := map[string]string{
			"X-Goog-Hash":                    wantHash,
			"X-Goog-Generation":              "1",
			"X-Goog-Metageneration":          "1",
			"X-Goog-Stored-Content-Length":   "5",
			"X-Goog-Stored-Content-Encoding": "identity",
		}
		for k, want := range checks {
			if got := hdr.Get(k); got != want {
				t.Errorf("%s: %s = %q, want %q", path, k, got, want)
			}
		}
	}

	// A ranged read still reports the identity of the whole stored object.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, g.url+"/storage/v1/b/hdr-bucket/o/obj.txt?alt=media", nil)
	req.Header.Set("Range", "bytes=0-1")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("X-Goog-Stored-Content-Length") != "5" {
		t.Errorf("range: %d, stored length %q", resp.StatusCode, resp.Header.Get("X-Goog-Stored-Content-Length"))
	}
}

func TestGCSEtagIsOpaqueAndChangesOnMetadataUpdate(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("etag-bucket")
	g.upload("etag-bucket", "o", "data")

	etagOf := func(body string) string {
		_, after, _ := strings.Cut(body, `"etag":"`)
		etag, _, _ := strings.Cut(after, `"`)

		return etag
	}

	_, _, first := g.do(http.MethodGet, "/storage/v1/b/etag-bucket/o/o", "")
	_, _, patched := g.do(http.MethodPatch, "/storage/v1/b/etag-bucket/o/o", `{"metadata":{"k":"v"}}`)

	e1, e2 := etagOf(first), etagOf(patched)
	if e1 == "" || e2 == "" || e1 == e2 {
		t.Fatalf("etag must change on a metadata-only update: %q -> %q", e1, e2)
	}

	for _, e := range []string{e1, e2} {
		if _, err := base64.StdEncoding.DecodeString(e); err != nil {
			t.Errorf("etag %q is not opaque base64: %v", e, err)
		}
	}
}

// TestGCSHeadHonorsGenerationAndPreconditions checks that HEAD on the XML path
// addresses the same generation, under the same conditions, as GET.
func TestGCSHeadHonorsGenerationAndPreconditions(t *testing.T) {
	g := newRawGCS(t)

	if status, _, body := g.do(http.MethodPost, "/storage/v1/b?project=p",
		`{"name":"head-bucket","versioning":{"enabled":true}}`); status != http.StatusOK {
		t.Fatalf("create bucket: %d %s", status, body)
	}

	g.upload("head-bucket", "v.txt", "v1")

	first, _ := g.send(http.MethodHead, "/head-bucket/v.txt", nil)
	gen1 := first.Header.Get("X-Goog-Generation")

	g.upload("head-bucket", "v.txt", "v2-longer")

	live, _ := g.send(http.MethodHead, "/head-bucket/v.txt", nil)
	gen2 := live.Header.Get("X-Goog-Generation")

	if gen1 == gen2 || live.ContentLength != int64(len("v2-longer")) {
		t.Fatalf("live HEAD: generation %s after %s, length %d", gen2, gen1, live.ContentLength)
	}

	cases := []struct {
		name, query string
		headers     map[string]string
		status      int
		generation  string
	}{
		{"archived generation", "?generation=" + gen1, nil, http.StatusOK, gen1},
		{"unknown generation", "?generation=999999", nil, http.StatusNotFound, ""},
		{"generation match", "", map[string]string{"X-Goog-If-Generation-Match": gen2}, http.StatusOK, gen2},
		{"generation mismatch", "", map[string]string{"X-Goog-If-Generation-Match": gen1}, http.StatusPreconditionFailed, ""},
		{"metageneration mismatch", "", map[string]string{"X-Goog-If-Metageneration-Match": "7"}, http.StatusPreconditionFailed, ""},
		{"generation not changed", "", map[string]string{"X-Goog-If-Generation-Not-Match": gen2}, http.StatusNotModified, ""},
		{
			"archived generation mismatch", "?generation=" + gen1,
			map[string]string{"X-Goog-If-Generation-Match": gen2}, http.StatusPreconditionFailed, "",
		},
	}

	check := func(name, query string, headers map[string]string, status int, generation string) {
		t.Helper()

		for _, method := range []string{http.MethodHead, http.MethodGet} {
			resp, _ := g.send(method, "/head-bucket/v.txt"+query, headers)
			if resp.StatusCode != status || resp.Header.Get("X-Goog-Generation") != generation {
				t.Errorf("%s, %s: %d generation %q, want %d %q",
					name, method, resp.StatusCode, resp.Header.Get("X-Goog-Generation"), status, generation)
			}
		}
	}

	for _, tc := range cases {
		check(tc.name, tc.query, tc.headers, tc.status, tc.generation)
	}

	// With the live object deleted, its generations stay readable by number.
	if status, _, body := g.do(http.MethodDelete, "/storage/v1/b/head-bucket/o/v.txt", ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d %s", status, body)
	}

	check("deleted object", "", nil, http.StatusNotFound, "")
	check("generation of a deleted object", "?generation="+gen1, nil, http.StatusOK, gen1)
}
