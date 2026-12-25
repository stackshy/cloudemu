package oci_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// TestGuardNoCatchAllOCI asks every handler of the OCI server, built the way
// serve builds it, whether it claims a request for an API version or a
// collection that does not exist. No handler may claim one; the listener
// answers it not-implemented. servetest.CatchAllFile lists today's
// catch-alls.
func TestGuardNoCatchAllOCI(t *testing.T) {
	d := ociserver.DriversFrom(cloudemu.NewOCI())
	d.K8sAPI = kubernetes.NewAPIServer()
	srv := ociserver.New(d)

	req := func(method, target string) func() *http.Request {
		return func() *http.Request {
			r := httptest.NewRequest(method, target, strings.NewReader("{}"))
			r.Header.Set("Content-Type", "application/json")

			return r
		}
	}

	servetest.CheckNoCatchAll(t, "oci", srv.Handlers(), map[string]func() *http.Request{
		"known-version": req(http.MethodGet, "/20160918/cloudemuNoSuchThings"),
		"other-version": req(http.MethodPost, "/20991231/cloudemuNoSuchThings"),
		"root-path":     req(http.MethodGet, "/cloudemu-no-such-route/x"),
	})
}
