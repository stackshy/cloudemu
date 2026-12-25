package aws

import (
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
)

// TestRoutingGoldenReachesEveryHandler checks that a row of the AWS port's
// routing golden reaches every handler of the port, wired like serve wires it
// (OCM and the Kubernetes data plane mounted). The golden runs in
// server/serverkit, which builds the port the way serve does; only this
// package can list the port's handlers.
func TestRoutingGoldenReachesEveryHandler(t *testing.T) {
	p := cloudemu.NewAWS()
	d := DriversFrom(p)
	d.K8sAPI = kubernetes.NewAPIServer()
	d.OCM = ocmserver.New(p.OCM)

	rows, err := servetest.ReadRoutingGolden("../serverkit/testdata/routing_golden.txt")
	if err != nil {
		t.Fatal(err)
	}

	hs, _ := handlers(d)
	servetest.CheckRoutingCoverage(t, rows, hs)
}
