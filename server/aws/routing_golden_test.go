package aws

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
	apigatewayv2driver "github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// servedGolden is the routing golden of the AWS port, which server/serverkit
// checks against the port serve builds.
const servedGolden = "../serverkit/testdata/routing_golden.txt"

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

	rows, err := servetest.ReadRoutingGolden(servedGolden)
	if err != nil {
		t.Fatal(err)
	}

	hs, _ := handlers(d)
	servetest.CheckRoutingCoverage(t, rows, hs)
}

