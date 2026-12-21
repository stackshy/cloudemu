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
