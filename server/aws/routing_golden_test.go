package aws

import (
	"context"
	"fmt"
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

// TestDeclaredRoutesMatchGolden resolves the [aws] rows of the AWS port's
// routing golden with a router built from the routes the port's handlers
// declare, wired like serve wires them. Only the handlers that declare routes
// take part, so a row is checked when its winner is one of them or when one
// of their routes claims it: a declared route never takes another handler's
// request. {api} is an HTTP API that exists.
func TestDeclaredRoutesMatchGolden(t *testing.T) {
	p := cloudemu.NewAWS()
	d := DriversFrom(p)
	d.K8sAPI = kubernetes.NewAPIServer()
	d.OCM = ocmserver.New(p.OCM)

	api, err := d.APIGatewayV2.CreateAPI(context.Background(), &apigatewayv2driver.CreateAPIInput{
		Name: "golden", ProtocolType: apigatewayv2driver.ProtocolHTTP,
	})
	if err != nil {
		t.Fatal(err)
	}

	all, _ := handlers(d)
	declaring := map[string]bool{}

	var hs []server.Handler

	for _, h := range all {
		if _, ok := h.(server.RouteDeclarer); ok {
			hs = append(hs, h)
			declaring[fmt.Sprintf("%T", h)] = true
		}
	}

	rt, err := server.NewRouter(hs)
	if err != nil {
		t.Fatal(err)
	}

	rows, err := servetest.ReadRoutingGolden(servedGolden)
	if err != nil {
		t.Fatal(err)
	}

	for i := range rows {
		row := rows[i]
		if row.Section != "aws" {
			continue
		}

		row.Host = strings.ReplaceAll(row.Host, "{api}", api.APIID)

		_, _, h := rt.Resolve(row.Request())
		got, want := fmt.Sprintf("%T", h), row.DeclaredWinner()

		if (h != nil || declaring[want]) && got != want {
			t.Errorf("%s: declared winner %s, want %s", row.Name(), got, want)
		}
	}
}
