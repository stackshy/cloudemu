package oci_test

import (
	"flag"
	"fmt"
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
		return fmt.Sprintf("%T", srv.Match(row.Request()))
	})

	servetest.CheckRoutingCoverage(t, rows, ociserver.Handlers(d))
}

// TestDeclaredRoutesMatchGolden resolves every golden row with a router built
// from the routes the OCI handlers declare. It must pick the golden winner,
// or the row's expected-after route.
func TestDeclaredRoutesMatchGolden(t *testing.T) {
	d := ociserver.DriversFrom(cloudemu.NewOCI())
	d.K8sAPI = kubernetes.NewAPIServer()

	rt, err := server.NewRouter(ociserver.Handlers(d))
	if err != nil {
		t.Fatal(err)
	}

	rows, err := servetest.ReadRoutingGolden("testdata/routing_golden.txt")
	if err != nil {
		t.Fatal(err)
	}

	for i := range rows {
		row := &rows[i]

		_, _, h := rt.Resolve(row.Request())
		if got := fmt.Sprintf("%T", h); got != row.DeclaredWinner() {
			t.Errorf("%s: declared winner %s, want %s", row.Name(), got, row.DeclaredWinner())
		}
	}
}
