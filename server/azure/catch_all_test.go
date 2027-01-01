package azure

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardNoCatchAllAzure asks every handler of the Azure dispatcher, built
// the way serve builds it, whether it claims a request for a resource provider
// namespace, a path or a host that does not exist. No handler may claim one;
// the listener answers it not-implemented. servetest.CatchAllFile lists
// today's catch-alls.
func TestGuardNoCatchAllAzure(t *testing.T) {
	_, _, hs := goldenAssemble(t)

	get := func(host, target string) func() *http.Request {
		return func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, target, http.NoBody)
			if host != "" {
				r.Host = host
			}

			return r
		}
	}

	const ns = "/providers/Microsoft.CloudEmuNoSuch"

	servetest.CheckNoCatchAll(t, "azure", hs, map[string]func() *http.Request{
		"arm-group-namespace":  get("", goldenSub+"/resourceGroups/rg"+ns+"/things/x?api-version=2099-01-01"),
		"arm-sub-namespace":    get("", goldenSub+ns+"/things?api-version=2099-01-01"),
		"arm-tenant-namespace": get("", ns+"/operations?api-version=2099-01-01"),
		"root-path":            get("", "/cloudemu-no-such-route/x"),
		"unknown-host":         get("cloudemu-no-such.example.test", "/cloudemu-no-such-route/x"),
	}, "root-path", "unknown-host")
}
