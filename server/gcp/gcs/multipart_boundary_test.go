package gcs_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
)

// multipartUploadBody frames a two-part multipart/related upload body (JSON
// metadata, then media) the way gcloud does, using boundary verbatim.
func multipartUploadBody(boundary, meta, media string) string {
	return "--" + boundary + "\r\n" +
		"content-type: application/json; charset=UTF-8\r\n\r\n" +
		meta + "\r\n" +
		"--" + boundary + "\r\n" +
		"content-type: text/plain\r\n\r\n" +
		media + "\r\n" +
		"--" + boundary + "--\r\n"
}

func postMultipart(t *testing.T, base string, hc *http.Client, contentType, body string) (int, []byte) {
	t.Helper()

	url := base + "/upload/storage/v1/b/photos/o?alt=json&uploadType=multipart"

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", contentType)

	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, raw
}

// TestMultipartUploadQuotedBoundary replays the #1817 capture: gcloud (via
// Python's email formatting) single-quotes the boundary, and extractBoundary
// only stripped double quotes, so the upload 400'd "malformed multipart body".
// The double-quoted and unquoted forms are covered here too so the fix cannot
// regress the clients that already worked.
func TestMultipartUploadQuotedBoundary(t *testing.T) {
	const boundary = "===============3139923462097642037=="

	cases := map[string]string{
		"single-quoted": "multipart/related; boundary='" + boundary + "'",
		"double-quoted": `multipart/related; boundary="` + boundary + `"`,
		"unquoted":      "multipart/related; boundary=" + boundary,
	}

	for name, contentType := range cases {
		t.Run(name, func(t *testing.T) {
			base, hc := newRawServer(t)
			mkBucket(t, base, hc, "photos")

			body := multipartUploadBody(boundary, `{"name":"hello.txt","contentType":"text/plain"}`, "hi\n")

			status, raw := postMultipart(t, base, hc, contentType, body)
			if status != http.StatusOK {
				t.Fatalf("upload status = %d, want 200; body: %s", status, raw)
			}

			if got := getMediaBytes(t, base, hc, "photos", "hello.txt"); string(got) != "hi\n" {
				t.Errorf("stored content = %q, want %q", got, "hi\n")
			}
		})
	}
}

// TestMultipartUploadUnbalancedBoundaryQuote makes sure the fix unquotes only a
// matched quote pair: an unbalanced quote must stay a boundary mismatch (400)
// rather than being blindly trimmed into a boundary that happens to match.
func TestMultipartUploadUnbalancedBoundaryQuote(t *testing.T) {
	base, hc := newRawServer(t)
	mkBucket(t, base, hc, "photos")

	body := multipartUploadBody("plain-boundary", `{"name":"hello.txt"}`, "hi\n")

	status, raw := postMultipart(t, base, hc, "multipart/related; boundary='plain-boundary", body)
	if status != http.StatusBadRequest {
		t.Fatalf("upload status = %d, want 400; body: %s", status, raw)
	}
}
