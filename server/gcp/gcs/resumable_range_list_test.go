package gcs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// newGCSTestClient spins up the GCS wire handler behind an httptest server and
// returns a real cloud.google.com/go/storage client pointed at it.
func newGCSTestClient(t *testing.T) *storage.Client {
	t.Helper()

	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	srv := gcpserver.New(gcpserver.Drivers{Storage: cloudP.GCS})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	client, err := storage.NewClient(context.Background(),
		option.WithEndpoint(ts.URL+"/storage/v1/"),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("storage.NewClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

func writeGCSObject(t *testing.T, ctx context.Context, bucket *storage.BucketHandle, name string, data []byte) {
	t.Helper()

	w := bucket.Object(name).NewWriter(ctx)
	if _, err := w.Write(data); err != nil {
		t.Fatalf("write %q: %v", name, err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close %q: %v", name, err)
	}
}

// TestSDKGCSResumableUpload verifies a >16MiB object (which the SDK sends as a
// multi-chunk resumable upload by default) round-trips byte-for-byte.
func TestSDKGCSResumableUpload(t *testing.T) {
	client := newGCSTestClient(t)
	ctx := context.Background()

	bucket := client.Bucket("bucket1")
	if err := bucket.Create(ctx, "p1", nil); err != nil {
		t.Fatalf("bucket.Create: %v", err)
	}

	// 17 MiB > the 16 MiB default chunk size, so the SDK uploads it resumably
	// across multiple Content-Range chunks that the handler must reassemble.
	const size = 17 << 20

	want := make([]byte, size)
	for i := range want {
		want[i] = byte(i*31 + 7)
	}

	w := bucket.Object("big").NewWriter(ctx)
	w.ContentType = "application/octet-stream"

	if _, err := w.Write(want); err != nil {
		t.Fatalf("Writer.Write: %v", err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("Writer.Close: %v", err)
	}

	rd, err := bucket.Object("big").NewReader(ctx)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}

	got, err := io.ReadAll(rd)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	_ = rd.Close()

	if len(got) != size {
		t.Fatalf("size mismatch: got=%d want=%d", len(got), size)
	}

	if !bytes.Equal(got, want) {
		t.Errorf("resumable upload assembled incorrectly: bytes differ")
	}

	attrs, err := bucket.Object("big").Attrs(ctx)
	if err != nil {
		t.Fatalf("Attrs: %v", err)
	}

	if attrs.Size != int64(size) {
		t.Errorf("Attrs.Size=%d want %d", attrs.Size, size)
	}
}

// TestResumableGappedChunkDoesNotTruncate drives the resumable protocol
// directly (the SDK only ever sends contiguous chunks) to prove that a chunk
// arriving after a gap is never accepted as final: it must not commit a
// truncated object even when its Content-Range claims to carry the last byte.
func TestResumableGappedChunkDoesNotTruncate(t *testing.T) {
	cloudP := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	srv := gcpserver.New(gcpserver.Drivers{Storage: cloudP.GCS})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	ctx := context.Background()

	client, err := storage.NewClient(ctx,
		option.WithEndpoint(ts.URL+"/storage/v1/"),
		option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()),
	)
	if err != nil {
		t.Fatalf("storage.NewClient: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	bucket := client.Bucket("bucket1")
	if err := bucket.Create(ctx, "p1", nil); err != nil {
		t.Fatalf("bucket.Create: %v", err)
	}

	httpc := ts.Client()

	// Initialise a resumable session and read back its session URI.
	initReq, _ := http.NewRequestWithContext(ctx, http.MethodPost,
		ts.URL+"/upload/storage/v1/b/bucket1/o?uploadType=resumable&name=gapped",
		strings.NewReader(`{"name":"gapped"}`))
	initReq.Header.Set("Content-Type", "application/json")

	initResp, err := httpc.Do(initReq)
	if err != nil {
		t.Fatalf("init: %v", err)
	}

	_ = initResp.Body.Close()

	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("init status=%d want 200", initResp.StatusCode)
	}

	loc := initResp.Header.Get("Location")
	if loc == "" {
		t.Fatal("init returned no Location session URI")
	}

	// resumeIncomplete asserts a chunk POST was acknowledged as "resume
	// incomplete" (200 + X-Http-Status-Code-Override: 308) rather than committing
	// the object.
	sendChunk := func(contentRange string, body []byte) *http.Response {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, loc, bytes.NewReader(body))
		req.Header.Set("Content-Range", contentRange)
		req.Header.Set("X-Guploader-No-308", "yes")

		resp, err := httpc.Do(req)
		if err != nil {
			t.Fatalf("chunk %q: %v", contentRange, err)
		}

		return resp
	}

	// First chunk (0-99) with the total still unknown → resume incomplete.
	r1 := sendChunk("bytes 0-99/*", bytes.Repeat([]byte("A"), 100))
	_ = r1.Body.Close()

	if got := r1.Header.Get("X-Http-Status-Code-Override"); got != "308" {
		t.Fatalf("first chunk override=%q want 308 (should be resume-incomplete)", got)
	}

	// Second chunk skips 100-199 and claims the final byte of a 300-byte object.
	// It must NOT be committed as a (truncated) object.
	r2 := sendChunk("bytes 200-299/300", bytes.Repeat([]byte("B"), 100))
	_ = r2.Body.Close()

	if r2.Header.Get("X-Http-Status-Code-Override") != "308" {
		t.Fatalf("gapped final chunk was committed (status=%d) — truncation bug", r2.StatusCode)
	}

	// The object must not exist: the upload never completed.
	if _, err := bucket.Object("gapped").Attrs(ctx); err == nil {
		t.Fatal("object was committed despite an incomplete (gapped) upload")
	}
}

// TestSDKGCSRangeReader verifies NewRangeReader returns exactly the requested
// byte slice (a 206 Partial Content on the wire), not the whole body.
func TestSDKGCSRangeReader(t *testing.T) {
	client := newGCSTestClient(t)
	ctx := context.Background()

	bucket := client.Bucket("bucket1")
	if err := bucket.Create(ctx, "p1", nil); err != nil {
		t.Fatalf("bucket.Create: %v", err)
	}

	content := []byte("0123456789abcdef")
	writeGCSObject(t, ctx, bucket, "k1", content)

	cases := []struct {
		name          string
		offset, count int64
		want          []byte
	}{
		{name: "mid-range", offset: 3, count: 5, want: content[3:8]},
		{name: "to-end", offset: 10, count: -1, want: content[10:]},
		{name: "suffix", offset: -4, count: -1, want: content[len(content)-4:]},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rd, err := bucket.Object("k1").NewRangeReader(ctx, tc.offset, tc.count)
			if err != nil {
				t.Fatalf("NewRangeReader(%d,%d): %v", tc.offset, tc.count, err)
			}

			got, err := io.ReadAll(rd)
			if err != nil {
				t.Fatalf("read: %v", err)
			}

			_ = rd.Close()

			if !bytes.Equal(got, tc.want) {
				t.Errorf("range bytes mismatch: got=%q want=%q", got, tc.want)
			}
		})
	}
}

// TestSDKGCSListDelimiterPagination verifies a delimiter listing paginated with
// a page size of 1 returns each common prefix exactly once (no duplication
// across pages) and surfaces every top-level object.
func TestSDKGCSListDelimiterPagination(t *testing.T) {
	client := newGCSTestClient(t)
	ctx := context.Background()

	bucket := client.Bucket("bucket1")
	if err := bucket.Create(ctx, "p1", nil); err != nil {
		t.Fatalf("bucket.Create: %v", err)
	}

	for _, name := range []string{"m1", "m2", "m3", "a/x", "b/x", "c/x"} {
		writeGCSObject(t, ctx, bucket, name, []byte("v"))
	}

	it := bucket.Objects(ctx, &storage.Query{Delimiter: "/"})
	it.PageInfo().MaxSize = 1 // force many small pages

	prefixCount := map[string]int{}
	objNames := map[string]bool{}

	for {
		attrs, err := it.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatalf("list: %v", err)
		}

		if attrs.Prefix != "" {
			prefixCount[attrs.Prefix]++
			continue
		}

		objNames[attrs.Name] = true
	}

	for _, p := range []string{"a/", "b/", "c/"} {
		if prefixCount[p] != 1 {
			t.Errorf("prefix %q count=%d want 1 (duplicated or missing across pages)", p, prefixCount[p])
		}
	}

	for _, n := range []string{"m1", "m2", "m3"} {
		if !objNames[n] {
			t.Errorf("top-level object %q missing from listing", n)
		}
	}
}

// TestSDKGCSDeleteBucketWithNoncurrentVersions verifies that a bucket holding
// only noncurrent (archived) object versions still refuses deletion, matching
// real GCS's 409 not-empty.
func TestSDKGCSDeleteBucketWithNoncurrentVersions(t *testing.T) {
	client := newGCSTestClient(t)
	ctx := context.Background()

	bucket := client.Bucket("bucket1")
	if err := bucket.Create(ctx, "p1", &storage.BucketAttrs{VersioningEnabled: true}); err != nil {
		t.Fatalf("bucket.Create: %v", err)
	}

	// Two writes leave one archived generation; deleting the live object leaves
	// no live object but retains the noncurrent version.
	writeGCSObject(t, ctx, bucket, "k1", []byte("v1"))
	writeGCSObject(t, ctx, bucket, "k1", []byte("v2"))

	if err := bucket.Object("k1").Delete(ctx); err != nil {
		t.Fatalf("delete live object: %v", err)
	}

	if err := bucket.Delete(ctx); err == nil {
		t.Errorf("bucket.Delete succeeded but noncurrent versions remain; expected not-empty error")
	}
}

// TestResumableInitUnknownBucket: a session cannot be started in a bucket that
// does not exist, on the plain upload path or gcloud's.
func TestResumableInitUnknownBucket(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("real-bucket")

	for _, prefix := range []string{"", "/resumable"} {
		path := func(bucket string) string {
			return prefix + "/upload/storage/v1/b/" + bucket + "/o?uploadType=resumable&name=x.txt"
		}

		status, hdr, body := g.do(http.MethodPost, path("no-such-bucket"), "{}")
		if status != http.StatusNotFound || hdr.Get("Location") != "" {
			t.Errorf("unknown bucket: %d, Location %q; want 404 and none", status, hdr.Get("Location"))
		}

		if !strings.Contains(body, `"reason":"notFound"`) || !strings.Contains(body, "no-such-bucket") {
			t.Errorf("unknown bucket: body %s", body)
		}

		if status, hdr, _ = g.do(http.MethodPost, path("real-bucket"), "{}"); status != http.StatusOK || hdr.Get("Location") == "" {
			t.Errorf("existing bucket: %d, Location %q; want 200 and a session", status, hdr.Get("Location"))
		}
	}
}

// TestResumableChunkMustMatchContentRange: a chunk whose body is not as long as
// its Content-Range says is refused and stores nothing, so the session can go on.
func TestResumableChunkMustMatchContentRange(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("len-bucket")

	_, hdr, _ := g.do(http.MethodPost, "/upload/storage/v1/b/len-bucket/o?uploadType=resumable&name=f.bin", "{}")
	session := hdr.Get("Location")

	steps := []struct {
		contentRange, body string
		status             int
		stored             string // Range header of the answer
	}{
		{"bytes 0-9/10", "01234", http.StatusBadRequest, ""},
		{"bytes */10", "0123456789", http.StatusBadRequest, ""},
		{"bytes 0-10/10", "0123456789X", http.StatusBadRequest, ""},
		{"bytes */10", "", http.StatusPermanentRedirect, ""},
		{"bytes 0-4/10", "01234", http.StatusPermanentRedirect, "bytes=0-4"},
		{"bytes 5-9/10", "56789XYZ", http.StatusBadRequest, ""},
		{"bytes */3", "", http.StatusBadRequest, ""},
		{"bytes */10", "", http.StatusPermanentRedirect, "bytes=0-4"},
		{"bytes 5-9/10", "56789", http.StatusOK, ""},
	}

	for _, s := range steps {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, session, strings.NewReader(s.body))
		if err != nil {
			t.Fatal(err)
		}

		req.Header.Set("Content-Range", s.contentRange)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}

		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != s.status || resp.Header.Get("Range") != s.stored {
			t.Fatalf("%s with %d bytes: %d Range %q (%s), want %d %q",
				s.contentRange, len(s.body), resp.StatusCode, resp.Header.Get("Range"), raw, s.status, s.stored)
		}

		if s.status == http.StatusBadRequest && !strings.Contains(string(raw), s.contentRange) {
			t.Errorf("%s: error does not name the range: %s", s.contentRange, raw)
		}
	}

	if _, _, got := g.do(http.MethodGet, "/storage/v1/b/len-bucket/o/f.bin?alt=media", ""); got != "0123456789" {
		t.Errorf("stored object = %q, want 0123456789", got)
	}
}

// TestResumableUploadWithoutContentRange: a request without a Content-Range
// header carries the whole object. Bytes the session already holds are ignored,
// and a header that is present but malformed is still refused.
func TestResumableUploadWithoutContentRange(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("whole-bucket")

	type step struct {
		header []string // Content-Range values, nil sends no header
		body   string
		status int
		want   string // part of the response body
	}

	for name, tc := range map[string]struct {
		steps  []step
		stored string
	}{
		"single request": {[]step{{nil, "hello", http.StatusOK, `"size":"5"`}}, "hello"},
		"empty object":   {[]step{{nil, "", http.StatusOK, `"size":"0"`}}, ""},
		"after a first part": {[]step{
			{[]string{"bytes 0-1/5"}, "he", http.StatusPermanentRedirect, ""},
			{nil, "hello", http.StatusOK, `"size":"5"`},
		}, "hello"},
		"overlapping chunk": {[]step{
			{[]string{"bytes 0-2/5"}, "hel", http.StatusPermanentRedirect, ""},
			{[]string{"bytes 1-4/5"}, "ello", http.StatusOK, `"size":"5"`},
		}, "hello"},
		"after refused requests": {[]step{
			{[]string{"0-4/5"}, "wrong", http.StatusBadRequest, "malformed Content-Range"},
			{[]string{""}, "wrong", http.StatusBadRequest, "malformed Content-Range"},
			{[]string{"bytes 0-2/5"}, "hel", http.StatusPermanentRedirect, ""},
			{nil, "he", http.StatusBadRequest, "already holds 3 byte(s), more than the 2 byte(s)"},
			{nil, "hello", http.StatusOK, `"size":"5"`},
		}, "hello"},
	} {
		t.Run(name, func(t *testing.T) {
			object := strings.ReplaceAll(name, " ", "-")
			_, hdr, _ := g.do(http.MethodPost, "/upload/storage/v1/b/whole-bucket/o?uploadType=resumable&name="+object, "{}")

			for _, s := range tc.steps {
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, hdr.Get("Location"), strings.NewReader(s.body))
				if err != nil {
					t.Fatal(err)
				}

				if s.header != nil {
					req.Header["Content-Range"] = s.header
				}

				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}

				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()

				if resp.StatusCode != s.status || !strings.Contains(string(raw), s.want) {
					t.Fatalf("Content-Range %q with body %q: %d %s, want %d %s", s.header, s.body, resp.StatusCode, raw, s.status, s.want)
				}
			}

			status, _, got := g.do(http.MethodGet, "/storage/v1/b/whole-bucket/o/"+object+"?alt=media", "")
			if status != http.StatusOK || got != tc.stored {
				t.Errorf("stored object = %d %q, want %q", status, got, tc.stored)
			}
		})
	}
}

// listNames returns the object names and prefixes of an objects.list request.
func listNames(g *rawGCS, bucket, query string) (items, prefixes []string) {
	g.t.Helper()

	status, _, body := g.do(http.MethodGet, "/storage/v1/b/"+bucket+"/o?"+query, "")
	if status != http.StatusOK {
		g.t.Fatalf("list %s: %d %s", query, status, body)
	}

	var res struct {
		Items    []struct{ Name string }
		Prefixes []string
	}

	if err := json.Unmarshal([]byte(body), &res); err != nil {
		g.t.Fatalf("list %s: %v", query, err)
	}

	for _, it := range res.Items {
		items = append(items, it.Name)
	}

	return items, res.Prefixes
}

// TestListObjectsFilters checks startOffset, endOffset, matchGlob and
// includeTrailingDelimiter on a live and on a versions=true listing.
func TestListObjectsFilters(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("list-filters")

	for _, name := range []string{"a/1.txt", "b/1.txt", "c.txt", "d/", "d/e/2.log"} {
		g.upload("list-filters", name, "x")
	}

	for _, tc := range []struct {
		query           string
		items, prefixes string
	}{
		{"startOffset=b/", "b/1.txt c.txt d/ d/e/2.log", ""},
		{"endOffset=c.txt", "a/1.txt b/1.txt", ""},
		{"startOffset=b/&endOffset=c.txt", "b/1.txt", ""},
		{"startOffset=b/&delimiter=/", "c.txt", "b/ d/"},
		{"delimiter=/", "c.txt", "a/ b/ d/"},
		{"delimiter=/&includeTrailingDelimiter=true", "c.txt d/", "a/ b/ d/"},
		{"matchGlob=**/*.txt", "a/1.txt b/1.txt c.txt", ""},
		{"matchGlob=*.txt", "c.txt", ""},
		{"matchGlob=**.txt&startOffset=b", "b/1.txt c.txt", ""},
		{"matchGlob=**.log&prefix=d/", "d/e/2.log", ""},
		{"matchGlob=**/&delimiter=/", "", "a/ b/ d/ d/e/"},
		{"matchGlob=*&delimiter=/", "c.txt", ""},
	} {
		for _, versions := range []string{"", "&versions=true"} {
			items, prefixes := listNames(g, "list-filters", tc.query+versions)
			if got := strings.Join(items, " "); got != tc.items {
				t.Errorf("%s: items = %q, want %q", tc.query+versions, got, tc.items)
			}

			if got := strings.Join(prefixes, " "); got != tc.prefixes {
				t.Errorf("%s: prefixes = %q, want %q", tc.query+versions, got, tc.prefixes)
			}
		}
	}

	for _, query := range []string{
		"matchGlob=*.txt&delimiter=-", "matchGlob=%7Ba/b,c%7D", "matchGlob=" + strings.Repeat("a", 1025),
	} {
		status, _, body := g.do(http.MethodGet, "/storage/v1/b/list-filters/o?"+query, "")
		if status != http.StatusBadRequest || !strings.Contains(body, `"reason":"invalidParameter"`) ||
			!strings.Contains(body, "matchGlob") {
			t.Errorf("%.40s: got %d %s, want 400 invalidParameter naming matchGlob", query, status, body)
		}
	}
}

// TestSDKGCSListFilters pages a filtered listing through the real SDK.
func TestSDKGCSListFilters(t *testing.T) {
	ctx := context.Background()
	bucket := newGCSTestClient(t).Bucket("sdk-list-filters")

	if err := bucket.Create(ctx, "p1", nil); err != nil {
		t.Fatalf("Create: %v", err)
	}

	for _, name := range []string{"a/obj1", "b/obj1", "b/obj2", "c/obj1", "d/obj1"} {
		writeGCSObject(t, ctx, bucket, name, []byte("x"))
	}

	it := bucket.Objects(ctx, &storage.Query{MatchGlob: "**obj1", StartOffset: "b/", EndOffset: "d/"})
	it.PageInfo().MaxSize = 1

	var names []string

	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}

		if err != nil {
			t.Fatalf("Next: %v", err)
		}

		names = append(names, attrs.Name)
	}

	if got := strings.Join(names, " "); got != "b/obj1 c/obj1" {
		t.Errorf("names = %q, want %q", got, "b/obj1 c/obj1")
	}
}

// TestListMaxResultsValidation checks maxResults, an unsigned 32-bit integer, on
// buckets.list and objects.list.
func TestListMaxResultsValidation(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("max-results")
	g.upload("max-results", "a", "x")
	g.upload("max-results", "b", "x")

	for _, list := range []string{"/storage/v1/b?project=p", "/storage/v1/b/max-results/o?prefix="} {
		for _, bad := range []string{"-1", "abc", "1.5", "4294967296"} {
			status, _, body := g.do(http.MethodGet, list+"&maxResults="+bad, "")
			if status != http.StatusBadRequest || !strings.Contains(body, `"reason":"invalidParameter"`) ||
				!strings.Contains(body, "maxResults") || !strings.Contains(body, "'"+bad+"'") {
				t.Errorf("%s maxResults=%s: got %d %s, want 400 invalidParameter", list, bad, status, body)
			}
		}

		for _, good := range []string{"", "1", "1000", "5000", "4294967295"} {
			if status, _, body := g.do(http.MethodGet, list+"&maxResults="+good, ""); status != http.StatusOK {
				t.Errorf("%s maxResults=%s: got %d %s, want 200", list, good, status, body)
			}
		}
	}

	if items, _ := listNames(g, "max-results", "maxResults=1"); len(items) != 1 {
		t.Errorf("maxResults=1 returned %v, want one object", items)
	}
}

// TestResumableInitMalformedMetadata checks that a resumable session does not
// start from a metadata body that is not a JSON object, while a missing body
// stays valid.
func TestResumableInitMalformedMetadata(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("resumable-json")

	const path = "/upload/storage/v1/b/resumable-json/o?uploadType=resumable&name=k"

	for _, bad := range []string{"{not json", `{"metadata":`, `["k"]`} {
		status, hdr, body := g.do(http.MethodPost, path, bad)
		if status != http.StatusBadRequest || !strings.Contains(body, `"reason":"parseError"`) || hdr.Get("Location") != "" {
			t.Errorf("body %q: got %d %s (Location %q), want 400 parseError", bad, status, body, hdr.Get("Location"))
		}
	}

	for _, good := range []string{"", " \n", `{"contentType":"text/plain"}`} {
		if status, hdr, body := g.do(http.MethodPost, path, good); status != http.StatusOK || hdr.Get("Location") == "" {
			t.Errorf("body %q: got %d %s, want 200 with a session URI", good, status, body)
		}
	}
}
