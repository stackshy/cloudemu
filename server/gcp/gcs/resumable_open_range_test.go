package gcs_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// The Node.js library uploads a stream of unknown size as "bytes 0-*/*" in one
// request, which is final when its body ends.
func TestResumableUploadOpenRange(t *testing.T) {
	tests := []struct {
		name   string
		chunks [][2]string // Content-Range and body
		status int
		want   string
	}{
		{"size unknown", [][2]string{{"bytes 0-*/*", "hello"}}, http.StatusOK, "hello"},
		{"empty object", [][2]string{{"bytes 0-*/*", ""}}, http.StatusOK, ""},
		{"size known", [][2]string{{"bytes 0-*/5", "hello"}}, http.StatusOK, "hello"},
		{"size known, body too short", [][2]string{{"bytes 0-*/9", "hello"}}, http.StatusPermanentRedirect, ""},
		{"resumed", [][2]string{{"bytes 0-2/*", "hel"}, {"bytes 3-*/*", "lo"}}, http.StatusOK, "hello"},
		{"after a gap", [][2]string{{"bytes 0-2/*", "hel"}, {"bytes 9-*/*", "lo"}}, http.StatusPermanentRedirect, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithProjectID("p1"))))
			t.Cleanup(ts.Close)

			do := func(method, url, contentRange, body string) (*http.Response, string) {
				t.Helper()

				req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}

				req.Header.Set("Content-Type", "application/json")

				if contentRange != "" {
					req.Header.Set("Content-Range", contentRange)
				}

				resp, err := http.DefaultTransport.RoundTrip(req)
				if err != nil {
					t.Fatal(err)
				}

				defer resp.Body.Close()

				got, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}

				return resp, string(got)
			}

			do(http.MethodPost, ts.URL+"/storage/v1/b?project=p1", "", `{"name":"photos"}`)

			start, _ := do(http.MethodPost, ts.URL+"/upload/storage/v1/b/photos/o?uploadType=resumable&name=k", "", `{}`)

			var last *http.Response
			for _, c := range tt.chunks {
				last, _ = do(http.MethodPut, start.Header.Get("Location"), c[0], c[1])
			}

			if last.StatusCode != tt.status {
				t.Fatalf("last chunk = %d, want %d", last.StatusCode, tt.status)
			}

			got, body := do(http.MethodGet, ts.URL+"/storage/v1/b/photos/o/k?alt=media", "", "")

			if tt.status != http.StatusOK {
				if got.StatusCode != http.StatusNotFound {
					t.Fatalf("an unfinished upload left an object: %d %q", got.StatusCode, body)
				}

				return
			}

			if got.StatusCode != http.StatusOK || body != tt.want {
				t.Fatalf("object = %d %q, want %q", got.StatusCode, body, tt.want)
			}
		})
	}
}
