package gcp_test

import (
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

var updateRoutingGolden = flag.Bool("update", false, "rewrite testdata/routing_golden.txt rows without an expected-after value")

const (
	goldenLoc  = "/v1/projects/demo/locations/us-central1"
	goldenWest = "/v1/projects/demo/locations/europe-west1"

	goldenKafkaBody = `{"capacityConfig":{"vcpuCount":"3","memoryBytes":"3221225472"},` +
		`"gcpConfig":{"accessConfig":{"networkConfigs":[{"subnet":"projects/demo/regions/us-central1/subnetworks/s"}]}}}`
	goldenFilestoreBody = `{"tier":"BASIC_HDD","fileShares":[{"name":"s","capacityGb":"1024"}],"networks":[{"network":"default"}]}`
	goldenRedisBody     = `{"tier":"BASIC","memorySizeGb":1}`
	goldenAlloyBody     = `{"networkConfig":{"network":"projects/demo/global/networks/default"}}`
)

// goldenSeed creates one resource per colliding service so ownership rules
// have something to see.
func goldenSeed(t *testing.T, srv *server.Server) {
	t.Helper()

	westKafka := strings.ReplaceAll(goldenKafkaBody, "us-central1", "europe-west1")

	seeds := []struct{ method, path, body string }{
		{http.MethodPost, goldenLoc + "/clusters", `{"cluster":{"name":"c1","initialNodeCount":1}}`},
		{http.MethodPost, goldenLoc + "/clusters?clusterId=k3", goldenKafkaBody},
		{http.MethodPost, goldenWest + "/clusters?clusterId=k2", westKafka},
		{http.MethodPost, goldenLoc + "/clusters?clusterId=a1", goldenAlloyBody},
		{http.MethodPost, goldenLoc + "/instances?instanceId=f1", goldenFilestoreBody},
		{http.MethodPost, goldenLoc + "/instances?instanceId=r1", goldenRedisBody},
		{http.MethodPost, goldenLoc + "/instances?instanceId=d1", `{"type":"BASIC"}`},
		{http.MethodPost, goldenLoc + "/instances?instanceId=s1", `{}`},
		{http.MethodPost, goldenLoc + "/endpoints?endpointId=ids1", `{"network":"default","severity":"INFORMATIONAL"}`},
		{http.MethodPost, "/v1/projects/demo/instances", `{"instanceId":"sp1","instance":{"config":"projects/demo/instanceConfigs/regional-us-central1","displayName":"sp1-name","nodeCount":1}}`},
		{http.MethodPost, goldenLoc + "/repositories?repositoryId=df1", `{"gitRemoteSettings":{"url":"https://example.com/r.git","defaultBranch":"main"}}`},
	}

	for _, s := range seeds {
		req := httptest.NewRequest(s.method, s.path, strings.NewReader(s.body))
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("seed %s %s: code=%d body=%s", s.method, s.path, rec.Code, rec.Body.String())
		}
	}
}

// goldenDrivers returns the GCP drivers the way serve wires them: with the
// shared Kubernetes data plane and an admin token.
func goldenDrivers() gcpserver.Drivers {
	d := gcpserver.DriversFrom(cloudemu.NewGCP())
	d.K8sAPI = kubernetes.NewAPIServer()
	d.AdminToken = "routing-golden-admin-token"

	return d
}

// goldenServer builds the GCP server the way serve does.
func goldenServer() *server.Server {
	return gcpserver.New(goldenDrivers())
}

// TestRoutingGolden pins which handler type the GCP server picks for each
// request shape, on a fresh server and on a seeded one, and that a row
// reaches every handler.
func TestRoutingGolden(t *testing.T) {
	seeded := goldenServer()
	goldenSeed(t, seeded)

	servers := map[string]*server.Server{"empty": goldenServer(), "seeded": seeded}

	rows := servetest.CheckRoutingGolden(t, "testdata/routing_golden.txt", *updateRoutingGolden, func(row servetest.RoutingRow) string {
		srv, ok := servers[row.Section]
		if !ok {
			t.Fatalf("%s: unknown scenario %q", row.Name(), row.Section)
		}

		return fmt.Sprintf("%T", srv.Match(gcpserver.NormalizeAlias(row.Request())))
	})

	servetest.CheckRoutingCoverage(t, rows, gcpserver.Handlers(goldenDrivers()))
}

// TestDeclaredRoutesMatchGolden resolves every golden row with a router built
// from the routes the GCP handlers declare, on an empty set of drivers and on
// a seeded one. It must pick the golden winner, or the row's expected-after
// route.
func TestDeclaredRoutesMatchGolden(t *testing.T) {
	routers := map[string]*server.Router{}

	for _, section := range []string{"empty", "seeded"} {
		d := goldenDrivers()
		if section == "seeded" {
			goldenSeed(t, gcpserver.New(d))
		}

		rt, err := server.NewRouter(gcpserver.Handlers(d), gcpserver.NormalizeAlias)
		if err != nil {
			t.Fatal(err)
		}

		routers[section] = rt
	}

	rows, err := servetest.ReadRoutingGolden("testdata/routing_golden.txt")
	if err != nil {
		t.Fatal(err)
	}

	for i := range rows {
		row := &rows[i]

		_, _, h := routers[row.Section].Resolve(row.Request())
		if got := fmt.Sprintf("%T", h); got != row.DeclaredWinner() {
			t.Errorf("%s: declared winner %s, want %s", row.Name(), got, row.DeclaredWinner())
		}
	}
}
