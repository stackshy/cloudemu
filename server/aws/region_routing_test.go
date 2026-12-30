package aws_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/server"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	apigwv2driver "github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// servedRegion takes r through every stage up to the handler and returns the
// region whose handlers serve it.
func servedRegion(t *testing.T, set *awsserver.RegionSet, r *http.Request) string {
	t.Helper()

	_, call, finish, err := set.Server().Pipeline().Run(r)
	finish(server.Result{})

	if err != nil {
		t.Fatalf("%s %s: %v", r.Method, r.URL, err)
	}

	return call.Scope.Region
}

// signedFor returns a request carrying a SigV4 Authorization header whose
// credential scope names region (the only place the wire states a region).
func signedFor(region string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential=AKID/20260101/"+region+"/s3/aws4_request, SignedHeaders=host, Signature=deadbeef")

	return r
}

// TestDefaultAndSignedRouting proves an unsigned request is served by the
// default region and builds nothing, and a signed request for another region
// builds that region exactly once.
func TestDefaultAndSignedRouting(t *testing.T) {
	var built atomic.Int64

	set := awsserver.NewRegionSet(cloudemu.NewAWS(), func(p *awsprovider.Provider) awsserver.Drivers {
		built.Add(1)

		return awsserver.DriversFrom(p)
	})

	if got := servedRegion(t, set, httptest.NewRequest(http.MethodGet, "/", nil)); got != regionEast || built.Load() != 1 {
		t.Fatalf("unsigned served by %q with %d regions built, want %q and the default one only", got, built.Load(), regionEast)
	}

	for range 2 {
		if got := servedRegion(t, set, signedFor(regionWest)); got != regionWest || built.Load() != 2 {
			t.Fatalf("signed served by %q with %d regions built, want %q and 2", got, built.Load(), regionWest)
		}
	}
}

// TestRegionBuiltOnce proves a burst of first requests to a NEW region builds
// it exactly once.
func TestRegionBuiltOnce(t *testing.T) {
	var built atomic.Int64

	set := awsserver.NewRegionSet(cloudemu.NewAWS(), func(p *awsprovider.Provider) awsserver.Drivers {
		if p.Region != regionEast {
			built.Add(1)
			time.Sleep(20 * time.Millisecond) // widen the window for a second build
		}

		return awsserver.DriversFrom(p)
	})

	var wg sync.WaitGroup

	for range 20 {
		wg.Go(func() {
			set.Server().ServeHTTP(httptest.NewRecorder(), signedFor("ap-south-1"))
		})
	}

	wg.Wait()

	if built.Load() != 1 {
		t.Fatalf("concurrent first requests built the region %d times, want 1", built.Load())
	}
}

// TestEnumeratesLiveRegions proves LiveProviders/LiveEngines report every
// built region, and that all region providers share the same global IAM.
func TestEnumeratesLiveRegions(t *testing.T) {
	base := cloudemu.NewAWS()
	set := awsserver.NewRegionSet(base, awsserver.DriversFrom)

	// Only the default region is live initially.
	if got := len(set.LiveProviders()); got != 1 {
		t.Fatalf("initial LiveProviders = %d, want 1 (default only)", got)
	}

	// Touch two more regions.
	w := set.GetOrCreate(regionWest)
	_ = set.GetOrCreate("eu-west-1")

	live := set.LiveProviders()
	if len(live) != 3 {
		t.Fatalf("LiveProviders = %d, want 3", len(live))
	}
	if len(set.LiveEngines()) != 3 {
		t.Fatalf("LiveEngines = %d, want 3", len(set.LiveEngines()))
	}

	// Every region shares the same global IAM.
	if w.IAM != base.IAM {
		t.Error("us-west-2 provider does not share the default's IAM")
	}

	// GetOrCreate("") maps to the default region and returns the base provider.
	if set.GetOrCreate("") != base {
		t.Error(`GetOrCreate("") did not return the default-region provider`)
	}
}

// TestCloseEndsEveryRegionsWork: Close ends the Live Tail sessions of every
// built region, and a second Close finds nothing left to do.
func TestCloseEndsEveryRegionsWork(t *testing.T) {
	base := cloudemu.NewAWS()
	set := awsserver.NewRegionSet(base, awsserver.DriversFrom)

	_ = set.GetOrCreate(regionWest)
	_ = set.GetOrCreate("eu-west-1")

	var sessions []logdriver.LiveTailSession

	for _, p := range set.LiveProviders() {
		g, err := p.CloudWatchLogs.CreateLogGroup(t.Context(), logdriver.LogGroupConfig{Name: "g"})
		if err != nil {
			t.Fatalf("CreateLogGroup in %s: %v", p.Region, err)
		}

		in := &logdriver.StartLiveTailInput{LogGroupIdentifiers: []string{strings.TrimSuffix(g.ResourceID, ":*")}}

		sess, err := p.CloudWatchLogs.StartLiveTail(t.Context(), in)
		if err != nil {
			t.Fatalf("StartLiveTail in %s: %v", p.Region, err)
		}

		sessions = append(sessions, sess)
	}

	for range 2 {
		if err := set.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}

	for i, sess := range sessions {
		drained := make(chan struct{})

		go func() {
			defer close(drained)

			for range sess.Updates() {
			}
		}()

		select {
		case <-drained:
		case <-time.After(5 * time.Second):
			t.Fatalf("session %d is still open after Close", i)
		}
	}
}

// TestSharedAPIIDPrefersDefaultRegion proves that when several regions hold
// the same API id, an unsigned invocation goes to the default region, and
// without it to the first region by name, never to one picked by map order.
func TestSharedAPIIDPrefersDefaultRegion(t *testing.T) {
	base := cloudemu.NewAWS()
	set := awsserver.NewRegionSet(base, awsserver.DriversFrom)

	api, err := set.GetOrCreate("eu-west-1").APIGatewayV2.CreateAPI(t.Context(),
		&apigwv2driver.CreateAPIInput{Name: "a", ProtocolType: "HTTP"})
	if err != nil {
		t.Fatalf("CreateAPI: %v", err)
	}

	snap, err := snapshottest.Take(t.Context(), set.GetOrCreate("eu-west-1").APIGatewayV2, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	assertRegion := func(want string) {
		t.Helper()

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = api.APIID + ".execute-api.localhost"

		for range 20 {
			if got := servedRegion(t, set, req); got != want {
				t.Fatalf("invocation served by %q, want %q", got, want)
			}
		}
	}

	for _, region := range []string{regionWest, "ap-south-1"} {
		if err := set.GetOrCreate(region).APIGatewayV2.Restore(t.Context(), snap); err != nil {
			t.Fatalf("Restore %s: %v", region, err)
		}
	}

	assertRegion("ap-south-1")

	if err := base.APIGatewayV2.Restore(t.Context(), snap); err != nil {
		t.Fatalf("Restore default: %v", err)
	}

	assertRegion(base.Region)
}

// TestExecuteAPIFallbacks proves the lookup of an API's region applies only
// to an unsigned call for a known id: an unknown id goes to the default region,
// and a signed call stays in its scope's region.
func TestExecuteAPIFallbacks(t *testing.T) {
	base := cloudemu.NewAWS()
	set := awsserver.NewRegionSet(base, awsserver.DriversFrom)

	api, err := set.GetOrCreate(regionWest).APIGatewayV2.CreateAPI(t.Context(),
		&apigwv2driver.CreateAPIInput{Name: "a", ProtocolType: "HTTP"})
	if err != nil {
		t.Fatalf("CreateAPI: %v", err)
	}

	cases := []struct {
		name, apiID string
		req         *http.Request
		want        string
	}{
		{"unsigned, known id", api.APIID, httptest.NewRequest(http.MethodGet, "/", nil), regionWest},
		{"unsigned, unknown id", "missing", httptest.NewRequest(http.MethodGet, "/", nil), regionEast},
		{"signed for another region", api.APIID, signedFor(regionEast), regionEast},
	}

	for _, tc := range cases {
		tc.req.Host = tc.apiID + ".execute-api.localhost"

		if got := servedRegion(t, set, tc.req); got != tc.want {
			t.Errorf("%s: served by %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestRegistryHostRouting proves an unsigned request to an ECR registry
// Host (docker push/pull) routes to the Host's region, that a SigV4 scope
// still wins over the Host, and that any other Host keeps the default region.
func TestRegistryHostRouting(t *testing.T) {
	set := awsserver.NewRegionSet(cloudemu.NewAWS(), awsserver.DriversFrom)

	cases := []struct {
		name, host string
		signed     bool
		want       string
	}{
		{"registry host", "000000000000.dkr.ecr.eu-central-1.amazonaws.com", false, "eu-central-1"},
		{"registry host with port", "000000000000.dkr.ecr.ap-south-1.amazonaws.com:4566", false, "ap-south-1"},
		{"sigv4 scope wins", "000000000000.dkr.ecr.eu-central-1.amazonaws.com", true, regionWest},
		{"localhost", "localhost:4566", false, regionEast},
		{"other amazonaws host", "ecr.eu-central-1.amazonaws.com", false, regionEast},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/v2/", nil)
		if tc.signed {
			req = signedFor(regionWest)
		}

		req.Host = tc.host

		if got := servedRegion(t, set, req); got != tc.want {
			t.Errorf("%s: served by %q, want %q", tc.name, got, tc.want)
		}
	}
}
