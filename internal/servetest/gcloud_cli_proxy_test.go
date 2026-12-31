//go:build unix

package servetest

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// TestGcloudProxyEnv: a call to a googleapis.com host through the proxy ends
// at the GCP listener, with the host and path the client sent.
func TestGcloudProxyEnv(t *testing.T) {
	gcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Host+r.URL.Path)
	}))
	t.Cleanup(gcp.Close)

	addr, ok := strings.CutPrefix(gcloudProxyEnv(t, gcp.URL)[0], "HTTPS_PROXY=")
	if !ok {
		t.Fatal("the first entry is not HTTPS_PROXY")
	}

	proxy, err := url.Parse(addr)
	if err != nil {
		t.Fatal(err)
	}

	tr := &http.Transport{
		Proxy:           http.ProxyURL(proxy),
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // the tunnel ends on this machine, as for gcloud
	}
	t.Cleanup(tr.CloseIdleConnections)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://servicenetworking.googleapis.com/v1/x", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "servicenetworking.googleapis.com/v1/x" {
		t.Errorf("answer = %q, %v; want the host and path of the call", body, err)
	}
}
