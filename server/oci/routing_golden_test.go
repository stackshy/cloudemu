package oci_test

import (
	"flag"
	"fmt"
	"net/http"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

var updateRoutingGolden = flag.Bool("update", false, "rewrite testdata/routing_golden.txt rows without an expected-after value")

// TestRoutingGolden pins which handler type the OCI server, built the way
// serve builds it, picks for each request shape, and that a row reaches
// every handler.
func TestRoutingGolden(t *testing.T) {
	d := ociserver.DriversFrom(cloudemu.NewOCI())
	d.K8sAPI = kubernetes.NewAPIServer()
	srv := ociserver.New(d)

	rows := servetest.CheckRoutingGolden(t, "testdata/routing_golden.txt", *updateRoutingGolden, func(row servetest.RoutingRow) string {
		return winner(srv, row.Request())
	})

	servetest.CheckRoutingCoverage(t, rows, ociserver.Handlers(d))
}

// winner is the type of the handler srv routes r to.
func winner(srv *server.Server, r *http.Request) string {
	_, _, h := srv.Resolve(r)

	return fmt.Sprintf("%T", h)
}
