package serverkit

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	apigatewayv2driver "github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// TestGuardEveryRouteNeedsAuth sends every row of the clouds' routing goldens
// without valid credentials to the listeners serve builds under
// --enforce-auth, through the admin front and the whole request chain. Each
// must be refused, except the rows marked public. A golden row reaches every
// handler of a cloud, so a new handler or an exemption of the auth gate is
// covered without a change here.
func TestGuardEveryRouteNeedsAuth(t *testing.T) {
	app := newTestApp(t, Config{
		Providers:   []string{providerAWS, providerAzure, providerGCP, providerOCI},
		Host:        "127.0.0.1",
		Ports:       map[string]string{},
		K8sPort:     "0",
		Admin:       true,
		EnforceAuth: true,
		Out:         io.Discard,
	})

	servers, _, err := app.buildServers()
	if err != nil {
		t.Fatal(err)
	}

	listeners := map[string]http.Handler{}

	for _, s := range servers {
		if hs, ok := s.(*httpServer); ok {
			listeners[hs.label] = hs.srv.Handler
		}
	}

	api, err := app.awsMux.GetOrCreate("").APIGatewayV2.CreateAPI(t.Context(), &apigatewayv2driver.CreateAPIInput{
		Name: "golden", ProtocolType: apigatewayv2driver.ProtocolHTTP,
	})
	if err != nil {
		t.Fatal(err)
	}

	uid, _ := app.k8s.RegisterCluster()
	placeholders := strings.NewReplacer("{api}", api.APIID, "{uid}", uid)

	for _, tc := range []struct{ golden, section, listener string }{
		{"testdata/routing_golden.txt", "aws", providerAWS},
		{"testdata/routing_golden.txt", "k8s", "kubernetes"},
		{"../azure/testdata/routing_golden.txt", "", providerAzure},
		{"../gcp/testdata/routing_golden.txt", "", providerGCP},
		{"../oci/testdata/routing_golden.txt", "", providerOCI},
	} {
		t.Run(tc.listener, func(t *testing.T) {
			h, ok := listeners[tc.listener]
			if !ok {
				t.Fatalf("serve builds no %s listener", tc.listener)
			}

			all, err := servetest.ReadRoutingGolden(tc.golden)
			if err != nil {
				t.Fatal(err)
			}

			var rows []servetest.RoutingRow

			for i := range all {
				if tc.section == "" || all[i].Section == tc.section {
					rows = append(rows, all[i])
				}
			}

			if len(rows) == 0 {
				t.Fatalf("%s has no [%s] rows", tc.golden, tc.section)
			}

			servetest.CheckRoutesNeedAuth(t, rows, func(row servetest.RoutingRow) *httptest.ResponseRecorder {
				row.Host, row.Target = placeholders.Replace(row.Host), placeholders.Replace(row.Target)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, row.Request())

				return rec
			})
		})
	}
}
