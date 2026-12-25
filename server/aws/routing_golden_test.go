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

// declaredRouting resolves requests with the routes the handlers of the AWS
// port declare, wired like serve wires them: the query router decides first,
// as in the server, and the query-form normalizer runs before the routes.
type declaredRouting struct {
	query  *queryRouter
	routes *server.Router
}

func newDeclaredRouting(t *testing.T, d Drivers) *declaredRouting {
	t.Helper()

	hs, sets := handlers(d)

	rt, err := server.NewRouter(hs, NormalizeQueryForm)
	if err != nil {
		t.Fatal(err)
	}

	return &declaredRouting{query: newQueryRouter(sets.query), routes: rt}
}

// winner is the type of the handler r reaches.
func (d *declaredRouting) winner(r *http.Request) string {
	if h, decided := d.query.route(r); decided {
		return fmt.Sprintf("%T", h)
	}

	_, _, h := d.routes.Resolve(r)

	return fmt.Sprintf("%T", h)
}

// TestDeclaredRoutesMatchGolden resolves the [aws] rows of the AWS port's
// routing golden with the declared routes. Each row must reach the handler
// the dispatcher picks today, including the rows pinned to a later winner.
// {api} is an HTTP API that exists.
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

	declared := newDeclaredRouting(t, d)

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

		if got := declared.winner(row.Request()); got != row.Winner {
			t.Errorf("%s: declared winner %s, want %s", row.Name(), got, row.Winner)
		}
	}
}

// TestDeclaredRoutesMatchQueryDispatch sends every query action, signed for
// each query service, unsigned with each API version, and naming no service,
// to the server and to the declared routes: both must pick the same handler.
func TestDeclaredRoutesMatchQueryDispatch(t *testing.T) {
	d := DriversFrom(cloudemu.NewAWS())
	srv, declared := New(d), newDeclaredRouting(t, d)

	type caller struct{ scope, version string }

	callers := []caller{{}}
	for scope := range queryHandlerTypes() {
		callers = append(callers, caller{scope: scope})
	}

	for _, version := range queryVersions() {
		callers = append(callers, caller{version: version})
	}

	for _, c := range callers {
		for _, action := range queryActions() {
			want := fmt.Sprintf("%T", srv.Match(queryPost("/", c.scope, action, c.version)))
			if got := declared.winner(queryPost("/", c.scope, action, c.version)); got != want {
				t.Errorf("scope %q, Version %q, Action %s: declared winner %s, the server picks %s",
					c.scope, c.version, action, got, want)
			}
		}
	}
}
