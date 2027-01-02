package gcs_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// rawGCS is a GCS wire server reachable both with the Go SDK and with plain HTTP
// requests, for tests that need exact paths, headers or bodies.
type rawGCS struct {
	t      *testing.T
	url    string
	client *storage.Client
}

func newRawGCS(t *testing.T) *rawGCS {
	t.Helper()

	srv := gcpserver.New(gcpserver.Drivers{Storage: cloudemu.NewGCP(config.WithGCPProjects("p1", "p", "p-a", "p-b", e2eProject)).GCS})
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

	client.SetRetry(storage.WithPolicy(storage.RetryNever))
	t.Cleanup(func() { _ = client.Close() })

	return &rawGCS{t: t, url: ts.URL, client: client}
}

// do sends a request and returns the status, headers and body.
func (g *rawGCS) do(method, path, body string) (int, http.Header, string) {
	g.t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, g.url+path, strings.NewReader(body))
	if err != nil {
		g.t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		g.t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, resp.Header, string(raw)
}

func (g *rawGCS) createBucket(name string) {
	g.t.Helper()

	if status, _, body := g.do(http.MethodPost, "/storage/v1/b?project=p", `{"name":"`+name+`"}`); status != http.StatusOK {
		g.t.Fatalf("create bucket %s: %d %s", name, status, body)
	}
}

func (g *rawGCS) upload(bucket, object, data string) {
	g.t.Helper()

	path := "/upload/storage/v1/b/" + bucket + "/o?uploadType=media&name=" + strings.ReplaceAll(object, "/", "%2F")
	if status, _, body := g.do(http.MethodPost, path, data); status != http.StatusOK {
		g.t.Fatalf("upload %s: %d %s", object, status, body)
	}
}

// send sends a bodyless request with exactly the given headers, so the client
// neither adds Accept-Encoding nor decompresses the answer by itself.
func (g *rawGCS) send(method, path string, headers map[string]string) (*http.Response, string) {
	g.t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, g.url+path, http.NoBody)
	if err != nil {
		g.t.Fatalf("new request: %v", err)
	}

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Transport: &http.Transport{DisableCompression: true, DisableKeepAlives: true}}

	resp, err := client.Do(req)
	if err != nil {
		g.t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		g.t.Fatalf("read %s %s: %v", method, path, err)
	}

	return resp, string(raw)
}
