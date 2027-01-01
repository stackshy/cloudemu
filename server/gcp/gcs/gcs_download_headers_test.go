package gcs_test

import (
	"bytes"
	"compress/gzip"
	"crypto/md5" //nolint:gosec // GCS md5Hash is a content digest
	"encoding/base64"
	"hash/crc32"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stretchr/testify/assert"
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

func TestGCSReadsSendStoredProperties(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("prop-bucket")

	w := g.client.Bucket("prop-bucket").Object("c.txt").NewWriter(t.Context())
	w.ContentType, w.CacheControl = "text/plain", "public, max-age=3600"
	w.ContentDisposition, w.ContentLanguage = "inline", "fr"

	if _, err := w.Write([]byte("xyz")); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"Cache-Control":       "public, max-age=3600",
		"Content-Disposition": "inline",
		"Content-Language":    "fr",
		"Content-Encoding":    "",
		"Content-Type":        "text/plain",
		"Accept-Ranges":       "bytes",
		"Last-Modified":       w.Attrs().Updated.UTC().Format(http.TimeFormat),
	}

	for _, rq := range []struct {
		method, path, byteRange string
		length                  int64
	}{
		{http.MethodGet, "/storage/v1/b/prop-bucket/o/c.txt?alt=media", "", 3},
		{http.MethodGet, "/prop-bucket/c.txt", "", 3},
		{http.MethodGet, "/prop-bucket/c.txt", "bytes=0-1", 2},
		{http.MethodHead, "/prop-bucket/c.txt", "", 3},
	} {
		headers := map[string]string{}
		if rq.byteRange != "" {
			headers["Range"] = rq.byteRange
		}

		resp, _ := g.send(rq.method, rq.path, headers)
		if resp.ContentLength != rq.length {
			t.Errorf("%s %s: length %d, want %d", rq.method, rq.path, resp.ContentLength, rq.length)
		}

		for k, v := range want {
			if got := resp.Header.Get(k); got != v {
				t.Errorf("%s %s: %s = %q, want %q", rq.method, rq.path, k, got, v)
			}
		}
	}

	// An object without these properties does not send empty headers.
	g.upload("prop-bucket", "bare.txt", "x")

	resp, _ := g.send(http.MethodGet, "/prop-bucket/bare.txt", nil)
	for _, k := range []string{"Cache-Control", "Content-Disposition", "Content-Language", "Content-Encoding"} {
		if v, ok := resp.Header[k]; ok {
			t.Errorf("unset %s sent as %q", k, v)
		}
	}
}

// TestGCSDecompressiveTranscoding follows the documented rules: a stored gzip
// object is decompressed unless the request accepts gzip or the object says
// no-transform.
func TestGCSDecompressiveTranscoding(t *testing.T) {
	const plain = "hello transcoding"

	var zipped bytes.Buffer

	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write([]byte(plain))

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	stored := zipped.String()

	g := newRawGCS(t)
	g.createBucket("gz-bucket")

	put := func(name, encoding, cacheControl, data string) {
		t.Helper()

		w := g.client.Bucket("gz-bucket").Object(name).NewWriter(t.Context())
		w.ContentType, w.ContentEncoding, w.CacheControl = "text/plain", encoding, cacheControl

		if _, err := w.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}

		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}

	put("z", "gzip", "", stored)
	put("fixed", "gzip", "public, No-Transform", stored)
	put("noenc", "", "", stored)
	put("notgzip", "gzip", "", "not gzip data")

	cases := []struct {
		name, object, accept, byteRange string
		status                          int
		encoding, body                  string
	}{
		{"accepted", "z", "gzip, deflate", "", http.StatusOK, "gzip", stored},
		{"accepted range", "z", "gzip", "bytes=0-3", http.StatusPartialContent, "gzip", stored[:4]},
		{"not accepted", "z", "", "", http.StatusOK, "", plain},
		{"refused", "z", "gzip;q=0, identity", "", http.StatusOK, "", plain},
		{"range ignored", "z", "", "bytes=0-3", http.StatusOK, "", plain},
		{"no-transform", "fixed", "", "", http.StatusOK, "gzip", stored},
		{"no encoding stored", "noenc", "", "", http.StatusOK, "", stored},
		{"data is not gzip", "notgzip", "", "", http.StatusOK, "gzip", "not gzip data"},
	}

	for _, tc := range cases {
		headers := map[string]string{}
		if tc.accept != "" {
			headers["Accept-Encoding"] = tc.accept
		}

		if tc.byteRange != "" {
			headers["Range"] = tc.byteRange
		}

		resp, body := g.send(http.MethodGet, "/gz-bucket/"+tc.object, headers)
		if resp.StatusCode != tc.status || resp.Header.Get("Content-Encoding") != tc.encoding || body != tc.body {
			t.Errorf("%s: %d encoding %q body %q, want %d %q %q",
				tc.name, resp.StatusCode, resp.Header.Get("Content-Encoding"), body, tc.status, tc.encoding, tc.body)
		}

		wantLength := int64(len(tc.body))
		if tc.body == plain {
			wantLength = -1 // a transcoded response carries no Content-Length
		}

		if resp.ContentLength != wantLength {
			t.Errorf("%s: Content-Length %d, want %d", tc.name, resp.ContentLength, wantLength)
		}
	}

	head, _ := g.send(http.MethodHead, "/gz-bucket/z", nil)
	if head.Header.Get("Content-Encoding") != "" || head.Header.Get("Content-Length") != "" {
		t.Errorf("transcoded HEAD: encoding %q length %q, want neither",
			head.Header.Get("Content-Encoding"), head.Header.Get("Content-Length"))
	}

	head, _ = g.send(http.MethodHead, "/gz-bucket/z", map[string]string{"Accept-Encoding": "gzip"})
	if head.Header.Get("Content-Encoding") != "gzip" || head.ContentLength != int64(len(stored)) {
		t.Errorf("HEAD accepting gzip: encoding %q length %d, want gzip %d",
			head.Header.Get("Content-Encoding"), head.ContentLength, len(stored))
	}

	// The Go SDK reads the decompressed content, or the stored bytes on request.
	for compressed, want := range map[bool]string{false: plain, true: stored} {
		rd, err := g.client.Bucket("gz-bucket").Object("z").ReadCompressed(compressed).NewReader(t.Context())
		if err != nil {
			t.Fatalf("NewReader(compressed=%v): %v", compressed, err)
		}

		got, err := io.ReadAll(rd)
		_ = rd.Close()

		if err != nil || string(got) != want {
			t.Errorf("SDK read (compressed=%v) = %q, %v; want %q", compressed, got, err, want)
		}
	}
}

func TestGCSMediaContentEncodingAndInvalidGzipHead(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("gzip-head")
	const upload = "/upload/storage/v1/b/gzip-head/o?uploadType=media&name=q&contentEncoding=gzip"
	status, _, body := g.do(http.MethodPost, upload, "plain")
	if status != http.StatusOK || !strings.Contains(body, `"contentEncoding":"gzip"`) {
		t.Fatalf("media insert = %d %s", status, body)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		resp, data := g.send(method, "/gzip-head/q", nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "gzip" || resp.ContentLength != 5 ||
			resp.Header.Get("Accept-Ranges") != "bytes" {
			t.Errorf("%s returned %d, headers %v", method, resp.StatusCode, resp.Header)
		}
		if method == http.MethodGet && data != "plain" {
			t.Errorf("stored bytes = %q", data)
		}
	}
}

// TestGCSTruncatedGzipServedAsStored: a valid gzip header over a cut stream is
// not transcoded, on GET and on HEAD.
func TestGCSTruncatedGzipServedAsStored(t *testing.T) {
	var buf bytes.Buffer

	zw := gzip.NewWriter(&buf)
	_, err := zw.Write([]byte(strings.Repeat("cloudemu", 100)))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	cut := buf.String()[:buf.Len()-12]

	g := newRawGCS(t)
	g.createBucket("gzip-cut")
	status, _, body := g.do(http.MethodPost,
		"/upload/storage/v1/b/gzip-cut/o?uploadType=media&name=q&contentEncoding=gzip", cut)
	require.Equal(t, http.StatusOK, status, body)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		resp, data := g.send(method, "/gzip-cut/q", nil)
		assert.Equal(t, http.StatusOK, resp.StatusCode, method)
		assert.Equal(t, "gzip", resp.Header.Get("Content-Encoding"), method)
		assert.EqualValues(t, len(cut), resp.ContentLength, method)

		if method == http.MethodGet {
			assert.Equal(t, cut, data)
		}
	}
}
