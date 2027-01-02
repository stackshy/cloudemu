package gcs_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5" //nolint:gosec // MD5 is the digest GCS reports
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const gzipUploads = "/upload/storage/v1/b/photos/o?"

func gzipped(t *testing.T, data string) string {
	t.Helper()

	var buf bytes.Buffer

	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(data)); err != nil {
		t.Fatalf("gzip: %v", err)
	}

	if err := zw.Close(); err != nil {
		t.Fatalf("gzip: %v", err)
	}

	return buf.String()
}

// sendGzip sends body with Content-Encoding: gzip, as gcloud storage cp
// --gzip-in-flight does, plus the given headers.
func (g *rawGCS) sendGzip(method, url, body string, headers map[string]string) (*http.Response, string) {
	g.t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		g.t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Encoding", "gzip")

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		g.t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		g.t.Fatalf("read %s %s: %v", method, url, err)
	}

	return resp, string(raw)
}

// wantStored checks that the object holds data uncompressed.
func (g *rawGCS) wantStored(name, data, contentEncoding string) {
	g.t.Helper()

	_, _, body := g.do(http.MethodGet, "/storage/v1/b/photos/o/"+name, "")

	var got struct{ Size, MD5Hash, ContentEncoding string }
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		g.t.Fatalf("metadata of %s: %v in %s", name, err, body)
	}

	sum := md5.Sum([]byte(data)) //nolint:gosec // MD5 is the digest GCS reports
	if got.MD5Hash != base64.StdEncoding.EncodeToString(sum[:]) || got.ContentEncoding != contentEncoding {
		g.t.Errorf("%s: metadata %+v, want the MD5 of the %d uploaded bytes and contentEncoding %q",
			name, got, len(data), contentEncoding)
	}

	_, media := g.send(http.MethodGet, "/storage/v1/b/photos/o/"+name+"?alt=media", map[string]string{"Accept-Encoding": "gzip"})
	if media != data {
		g.t.Errorf("%s: stored %d bytes that differ from the %d uploaded", name, len(media), len(data))
	}
}

// TestGzipInFlightUpload uploads with gzip transport encoding: "Both the local
// files and Cloud Storage objects remain uncompressed"
// (https://docs.cloud.google.com/sdk/gcloud/reference/storage/cp).
func TestGzipInFlightUpload(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("photos")

	data := strings.Repeat("in flight\n", 1000)

	t.Run("media", func(t *testing.T) {
		resp, body := g.sendGzip(http.MethodPost, g.url+gzipUploads+"uploadType=media&name=media", gzipped(t, data), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("upload = %d %s", resp.StatusCode, body)
		}

		g.wantStored("media", data, "")
	})

	t.Run("multipart", func(t *testing.T) {
		resp, body := g.sendGzip(http.MethodPost, g.url+gzipUploads+"uploadType=multipart",
			gzipped(t, multipartUploadBody("b1", `{"name":"multipart"}`, data)),
			map[string]string{"Content-Type": "multipart/related; boundary='b1'"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("upload = %d %s", resp.StatusCode, body)
		}

		g.wantStored("multipart", data, "")
	})

	// gcloud compresses each chunk by itself and counts uncompressed bytes in
	// Content-Range.
	t.Run("resumable", func(t *testing.T) {
		_, header, _ := g.do(http.MethodPost, gzipUploads+"uploadType=resumable&name=resumable", "")
		session := header.Get("Location")

		resp, body := g.sendGzip(http.MethodPut, session, gzipped(t, data[:6000]),
			map[string]string{"Content-Range": "bytes 0-5999/10000"})
		if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Range") != "bytes=0-5999" {
			t.Fatalf("first chunk = %d, Range %q, %s", resp.StatusCode, resp.Header.Get("Range"), body)
		}

		// A status check has no body to decompress.
		resp, body = g.sendGzip(http.MethodPut, session, "", map[string]string{"Content-Range": "bytes */10000"})
		if resp.StatusCode != http.StatusPermanentRedirect {
			t.Fatalf("status check = %d %s", resp.StatusCode, body)
		}

		resp, body = g.sendGzip(http.MethodPut, session, gzipped(t, data[6000:]),
			map[string]string{"Content-Range": "bytes 6000-9999/10000"})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("last chunk = %d %s", resp.StatusCode, body)
		}

		g.wantStored("resumable", data, "")
	})
}

// TestGzipObjectStaysCompressed keeps the data of an object whose metadata says
// gzip: contentEncoding describes the object, not the request.
func TestGzipObjectStaysCompressed(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("photos")

	zipped := gzipped(t, "stored compressed")

	status, raw := postMultipart(t, g.url, http.DefaultClient, "multipart/related; boundary=b1",
		multipartUploadBody("b1", `{"name":"local","contentEncoding":"gzip"}`, zipped))
	if status != http.StatusOK {
		t.Fatalf("upload = %d %s", status, raw)
	}

	g.wantStored("local", zipped, "gzip")
}

// TestGzipUploadBadBody sends bodies that are not a complete gzip stream: they
// are refused with the reason, and nothing is stored.
func TestGzipUploadBadBody(t *testing.T) {
	g := newRawGCS(t)
	g.createBucket("photos")

	whole := gzipped(t, "cut short")

	for name, body := range map[string]string{"plain": "not gzip data", "truncated": whole[:len(whole)-4]} {
		_, header, _ := g.do(http.MethodPost, gzipUploads+"uploadType=resumable&name="+name, "")

		for kind, url := range map[string]string{
			"media":     g.url + gzipUploads + "uploadType=media&name=" + name,
			"multipart": g.url + gzipUploads + "uploadType=multipart&name=" + name,
			"resumable": header.Get("Location"),
		} {
			resp, answer := g.sendGzip(http.MethodPost, url, body,
				map[string]string{"Content-Type": "multipart/related; boundary=b1"})
			if resp.StatusCode != http.StatusBadRequest || !strings.Contains(answer, "Content-Encoding: gzip") {
				t.Errorf("%s %s = %d %s, want 400 naming Content-Encoding: gzip", name, kind, resp.StatusCode, answer)
			}
		}

		if status, _, _ := g.do(http.MethodGet, "/storage/v1/b/photos/o/"+name, ""); status != http.StatusNotFound {
			t.Errorf("%s: object read = %d, want 404", name, status)
		}
	}
}
