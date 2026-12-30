//go:build unix

package servetest

import (
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"
)

// GcloudProxyEnv starts a proxy for the APIs gcloud has no endpoint override
// for, such as Service Networking, and returns the environment that makes
// gcloud use it. Every tunnel ends at a TLS server on 127.0.0.1 that forwards
// to inst's GCP listener, whatever host gcloud asked for. gcloud skips the
// certificate check, which is safe because no tunnel leaves this machine.
func GcloudProxyEnv(tb testing.TB, inst *Instance) []string {
	tb.Helper()

	return gcloudProxyEnv(tb, inst.URL[GCP])
}

func gcloudProxyEnv(tb testing.TB, gcp string) []string {
	tb.Helper()

	target, err := url.Parse(gcp)
	if err != nil || target.Host == "" {
		tb.Fatalf("servetest: gcp listener %q: %v", gcp, err)
	}

	front := httptest.NewTLSServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
	}})
	tb.Cleanup(front.Close)

	proxy := startProxy(tb, front.Listener.Addr().String()).URL

	return []string{"HTTPS_PROXY=" + proxy, "https_proxy=" + proxy, "CLOUDSDK_AUTH_DISABLE_SSL_VALIDATION=true"}
}
