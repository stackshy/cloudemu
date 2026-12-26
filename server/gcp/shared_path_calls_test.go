package gcp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// callLog names the driver calls it sees and fails the next one with fail.
type callLog struct {
	mu    sync.Mutex
	calls []string
	fail  error
}

func (l *callLog) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	l.mu.Lock()
	l.calls = append(l.calls, c.Native+"."+c.Operation)
	err := l.fail
	l.fail = nil
	l.mu.Unlock()

	if err != nil {
		return err
	}

	return next(ctx)
}

// restart forgets the calls so far and fails the next call with err.
func (l *callLog) restart(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.calls, l.fail = nil, err
}

func (l *callLog) seen() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return slices.Clone(l.calls)
}

// TestSharedPathCallsOneDriver reads a GKE cluster on the path GKE, AlloyDB
// and Managed Kafka share. Only the reads of the answer are driver calls, so a
// fault for one call reaches the client and is not used up by routing.
func TestSharedPathCallsOneDriver(t *testing.T) {
	log := &callLog{}
	srv := gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP(config.WithInterceptors(log))))

	send := func(method, path, body string) int {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))

		return rec.Code
	}

	if code := send(http.MethodPost, goldenLoc+"/clusters", `{"cluster":{"name":"c1","initialNodeCount":1}}`); code != http.StatusOK {
		t.Fatalf("create cluster: %d", code)
	}

	log.restart(nil)

	if code := send(http.MethodGet, goldenLoc+"/clusters/c1", ""); code != http.StatusOK {
		t.Fatalf("get cluster: %d", code)
	}

	if got := log.seen(); !slices.Equal(got, []string{"gke.GetCluster", "gke.ListNodePools"}) {
		t.Errorf("driver calls = %v, want one gke.GetCluster and its node pools", got)
	}

	log.restart(cerrors.New(cerrors.FailedPrecondition, "injected"))

	if code := send(http.MethodGet, goldenLoc+"/clusters/c1", ""); code != http.StatusBadRequest {
		t.Errorf("get cluster with an injected fault: %d, want 400", code)
	}
}

// TestChooseUsesProbesOnly routes the shared paths with a fault waiting for the
// next driver call: the owner of each resource still wins, and routing makes no
// driver call that could use the fault up.
func TestChooseUsesProbesOnly(t *testing.T) {
	log := &callLog{}
	d := gcpserver.DriversFrom(cloudemu.NewGCP(config.WithInterceptors(log)))
	srv := gcpserver.New(d)

	for _, seed := range []struct{ path, body string }{
		{goldenLoc + "/clusters", `{"cluster":{"name":"g1","initialNodeCount":1}}`},
		{goldenLoc + "/clusters?clusterId=a1", `{"networkConfig":{"network":"projects/p/global/networks/default"}}`},
		{goldenLoc + "/clusters?clusterId=k1", `{"capacityConfig":{"vcpuCount":"3","memoryBytes":"3221225472"},` +
			`"gcpConfig":{"accessConfig":{"networkConfigs":[{"subnet":"projects/p/regions/us-central1/subnetworks/s"}]}}}`},
		{goldenLoc + "/instances?instanceId=f1", `{"tier":"BASIC_HDD","fileShares":[{"name":"s","capacityGb":"1024"}],` +
			`"networks":[{"network":"default"}]}`},
		{goldenLoc + "/instances?instanceId=d1", `{"type":"BASIC"}`},
		{goldenLoc + "/instances?instanceId=s1", `{}`},
		{goldenLoc + "/endpoints?endpointId=e1", `{"network":"default","severity":"INFORMATIONAL"}`},
		{goldenLoc + "/repositories?repositoryId=r1", `{"gitRemoteSettings":{"url":"https://example.com/r.git","defaultBranch":"main"}}`},
		{"/v1/projects/p/instances", `{"instanceId":"sp1","instance":{"config":"projects/p/instanceConfigs/regional-us-central1",` +
			`"displayName":"sp1-name","nodeCount":1}}`},
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, seed.path, strings.NewReader(seed.body)))

		if rec.Code != http.StatusOK {
			t.Fatalf("seed %s: %d %s", seed.path, rec.Code, rec.Body)
		}
	}

	routes, err := server.NewRouter(gcpserver.Handlers(d), gcpserver.NormalizeAlias)
	if err != nil {
		t.Fatal(err)
	}

	log.restart(cerrors.New(cerrors.FailedPrecondition, "injected"))

	for path, want := range map[string]string{
		goldenLoc + "/clusters":                              "*gke.Handler",
		goldenLoc + "/clusters/g1":                           "*gke.Handler",
		goldenLoc + "/clusters/a1":                           "*alloydb.Handler",
		goldenLoc + "/clusters/k1":                           "*managedkafka.Handler",
		goldenLoc + "/clusters/k1/topics":                    "*managedkafka.Handler",
		goldenLoc + "/clusters/missing":                      "*gke.Handler",
		goldenLoc + "/instances/f1":                          "*filestore.Handler",
		goldenLoc + "/instances/d1":                          "*datafusion.Handler",
		goldenLoc + "/instances/s1":                          "*securesourcemanager.Handler",
		goldenLoc + "/instances/missing":                     "*memorystore.Handler",
		goldenLoc + "/endpoints/e1":                          "*cloudids.Handler",
		goldenLoc + "/repositories/r1":                       "*dataform.Handler",
		"/v1/projects/p/instances/sp1":                       "*spanner.Handler",
		"/v1/projects/p/instances/missing":                   "*cloudsql.Handler",
		goldenLoc + "/operations/op-of-no-one":               "*lro.Handler",
		goldenLoc + "/services/missing":                      "*metastore.Handler",
		"/file.googleapis.com" + goldenLoc + "/instances/d1": "*filestore.Handler",
	} {
		r := httptest.NewRequest(http.MethodGet, path, http.NoBody)

		_, _, h := routes.Resolve(r)
		if got := fmt.Sprintf("%T", h); got != want {
			t.Errorf("GET %s: declared winner %s, want %s", path, got, want)
		}

		if got := fmt.Sprintf("%T", srv.Match(gcpserver.NormalizeAlias(r))); got != want {
			t.Errorf("GET %s: dispatched to %s, want %s", path, got, want)
		}
	}

	if got := log.seen(); len(got) != 0 {
		t.Errorf("routing made driver calls: %v", got)
	}
}
