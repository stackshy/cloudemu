package gcs_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestResumableUploadGcloudPath uploads in two chunks on the path gcloud uses
// for large files, /resumable/upload/..., which used to answer 405 (#1823).
func TestResumableUploadGcloudPath(t *testing.T) {
	base, hc := newRawServer(t)
	mkBucket(t, base, hc, "photos")

	send := func(method, url, contentRange string, body []byte) *http.Response {
		t.Helper()

		req, err := http.NewRequestWithContext(context.Background(), method, url, bytes.NewReader(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}

		if contentRange != "" {
			req.Header.Set("Content-Range", contentRange)
		}

		resp, err := hc.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, url, err)
		}

		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		return resp
	}

	const path = "/resumable/upload/storage/v1/b/photos/o"

	resp := send(http.MethodPost, base+path+"?alt=json&uploadType=resumable", "", []byte(`{"name":"big.bin"}`))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session start status = %d, want 200", resp.StatusCode)
	}

	session := resp.Header.Get("Location")
	if !strings.HasPrefix(session, base+path+"?") {
		t.Fatalf("session URI = %q, want it on %s", session, path)
	}

	first, last := bytes.Repeat([]byte("a"), 100), bytes.Repeat([]byte("b"), 50)

	resp = send(http.MethodPut, session, "bytes 0-99/*", first)
	if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Range") != "bytes=0-99" {
		t.Fatalf("first chunk = %d, Range %q; want 308, bytes=0-99", resp.StatusCode, resp.Header.Get("Range"))
	}

	if resp = send(http.MethodPut, session, "bytes 100-149/150", last); resp.StatusCode != http.StatusOK {
		t.Fatalf("last chunk status = %d, want 200", resp.StatusCode)
	}

	if got := getMediaBytes(t, base, hc, "photos", "big.bin"); !bytes.Equal(got, append(first, last...)) {
		t.Errorf("stored %d bytes that differ from the uploaded 150", len(got))
	}
}
