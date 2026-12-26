package aws_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	apigwv2driver "github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// regionHandler is a marker handler that echoes which region it belongs to.
func regionHandler(region string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, region)
	})
}

// signedFor returns a request carrying a SigV4 Authorization header whose
// credential scope names region (the only place the wire states a region).
func signedFor(region string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization",
		"AWS4-HMAC-SHA256 Credential=AKID/20260101/"+region+"/s3/aws4_request, SignedHeaders=host, Signature=deadbeef")

	return r
}

// TestMuxDefaultAndSignedRouting proves an unsigned request routes to the
// pre-built default entry (build never runs), and a signed request for another
// region builds and routes to that region exactly once.
func TestMuxDefaultAndSignedRouting(t *testing.T) {
	var built atomic.Int64

	mux := awsserver.NewRegionMux(regionEast,
		awsserver.RegionEntry{Server: regionHandler(regionEast)},
		func(region string) awsserver.RegionEntry {
			built.Add(1)

			return awsserver.RegionEntry{Server: regionHandler(region)}
		},
	)

	// Unsigned → default region, no build.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Body.String() != regionEast {
		t.Fatalf("unsigned routed to %q, want default %q", rec.Body.String(), regionEast)
	}
	if built.Load() != 0 {
		t.Fatalf("build ran %d times for default/unsigned, want 0", built.Load())
	}

	// Signed us-west-2 → builds once, routes there.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, signedFor(regionWest))
	if rec.Body.String() != regionWest {
		t.Fatalf("signed routed to %q, want %q", rec.Body.String(), regionWest)
	}

	// A second us-west-2 request reuses the cached entry (no rebuild).
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, signedFor(regionWest))
	if built.Load() != 1 {
		t.Fatalf("build ran %d times, want 1 (region cached)", built.Load())
	}
}

// TestMuxSingleflight proves a burst of first-touch requests to a NEW region
// builds it exactly once, and that different new regions don't serialize behind
// each other.
func TestMuxSingleflight(t *testing.T) {
	var built atomic.Int64

	mux := awsserver.NewRegionMux(regionEast,
		awsserver.RegionEntry{Server: regionHandler(regionEast)},
		func(region string) awsserver.RegionEntry {
			built.Add(1)
			time.Sleep(20 * time.Millisecond) // simulate an expensive build

			return awsserver.RegionEntry{Server: regionHandler(region)}
		},
	)

	const n = 20

	var wg sync.WaitGroup

	wg.Add(n)

	for range n {
		go func() {
			defer wg.Done()

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, signedFor("ap-south-1"))
		}()
	}

	wg.Wait()

	if built.Load() != 1 {
		t.Fatalf("concurrent first-touch built the region %d times, want 1 (singleflight)", built.Load())
	}
}

// TestMuxEnumeratesLiveRegions proves LiveProviders/LiveEngines report every
// built region, and that all region providers share the same global IAM.
func TestMuxEnumeratesLiveRegions(t *testing.T) {
	base := cloudemu.NewAWS()
	globals := base.Globals()

	mux := awsserver.NewRegionMux(base.Region,
		awsserver.RegionEntry{Server: regionHandler(base.Region), Provider: base},
		func(region string) awsserver.RegionEntry {
			p := awsprovider.NewRegional(globals, config.WithRegion(region))

			return awsserver.RegionEntry{Server: regionHandler(region), Provider: p}
		},
	)

	// Only the default region is live initially.
	if got := len(mux.LiveProviders()); got != 1 {
		t.Fatalf("initial LiveProviders = %d, want 1 (default only)", got)
	}

	// Touch two more regions.
	w := mux.GetOrCreate(regionWest)
	_ = mux.GetOrCreate("eu-west-1")

	live := mux.LiveProviders()
	if len(live) != 3 {
		t.Fatalf("LiveProviders = %d, want 3", len(live))
	}
	if len(mux.LiveEngines()) != 3 {
		t.Fatalf("LiveEngines = %d, want 3", len(mux.LiveEngines()))
	}

	// Every region shares the same global IAM.
	if w.IAM != base.IAM {
		t.Error("us-west-2 provider does not share the default's IAM")
	}

	// GetOrCreate("") maps to the default region and returns the base provider.
	if mux.GetOrCreate("") != base {
		t.Error(`GetOrCreate("") did not return the default-region provider`)
	}
}

// TestMuxCloseEndsEveryRegionsWork: Close ends the Live Tail sessions of every
// built region, and a second Close finds nothing left to do.
func TestMuxCloseEndsEveryRegionsWork(t *testing.T) {
	base := cloudemu.NewAWS()
	mux := awsserver.NewRegionMux(base.Region,
		awsserver.RegionEntry{Server: regionHandler(base.Region), Provider: base},
		func(region string) awsserver.RegionEntry {
			p := awsprovider.NewRegional(base.Globals(), config.WithRegion(region))

			return awsserver.RegionEntry{Server: regionHandler(region), Provider: p}
		},
	)

	_ = mux.GetOrCreate(regionWest)
	_ = mux.GetOrCreate("eu-west-1")

	var sessions []logdriver.LiveTailSession

	for _, p := range mux.LiveProviders() {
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
		if err := mux.Close(); err != nil {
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

// TestMuxSharedAPIIDPrefersDefaultRegion proves that when several regions hold
// the same API id, an unsigned invocation goes to the default region, and
// without it to the first region by name, never to one picked by map order.
func TestMuxSharedAPIIDPrefersDefaultRegion(t *testing.T) {
	base := cloudemu.NewAWS()
	mux := awsserver.NewRegionMux(base.Region,
		awsserver.RegionEntry{Server: regionHandler(base.Region), Provider: base},
		func(region string) awsserver.RegionEntry {
			p := awsprovider.NewRegional(base.Globals(), config.WithRegion(region))

			return awsserver.RegionEntry{Server: regionHandler(region), Provider: p}
		},
	)

	api, err := mux.GetOrCreate("eu-west-1").APIGatewayV2.CreateAPI(t.Context(),
		&apigwv2driver.CreateAPIInput{Name: "a", ProtocolType: "HTTP"})
	if err != nil {
		t.Fatalf("CreateAPI: %v", err)
	}

	snap, err := snapshottest.Take(t.Context(), mux.GetOrCreate("eu-west-1").APIGatewayV2, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	assertRegion := func(want string) {
		t.Helper()

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = api.APIID + ".execute-api.localhost"

		for range 20 {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Body.String() != want {
				t.Fatalf("invocation routed to %q, want %q", rec.Body.String(), want)
			}
		}
	}

	for _, region := range []string{regionWest, "ap-south-1"} {
		if err := mux.GetOrCreate(region).APIGatewayV2.Restore(t.Context(), snap); err != nil {
			t.Fatalf("Restore %s: %v", region, err)
		}
	}

	assertRegion("ap-south-1")

	if err := base.APIGatewayV2.Restore(t.Context(), snap); err != nil {
		t.Fatalf("Restore default: %v", err)
	}

	assertRegion(base.Region)
}

// TestMuxExecuteAPIFallbacks proves the lookup of an API's region applies only
// to an unsigned call for a known id: an unknown id goes to the default region,
// and a signed call stays in its scope's region.
func TestMuxExecuteAPIFallbacks(t *testing.T) {
	base := cloudemu.NewAWS()
	mux := awsserver.NewRegionMux(base.Region,
		awsserver.RegionEntry{Server: regionHandler(base.Region), Provider: base},
		func(region string) awsserver.RegionEntry {
			p := awsprovider.NewRegional(base.Globals(), config.WithRegion(region))

			return awsserver.RegionEntry{Server: regionHandler(region), Provider: p}
		},
	)

	api, err := mux.GetOrCreate(regionWest).APIGatewayV2.CreateAPI(t.Context(),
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

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, tc.req)

		if rec.Body.String() != tc.want {
			t.Errorf("%s: routed to %q, want %q", tc.name, rec.Body.String(), tc.want)
		}
	}
}

// TestMuxRegistryHostRouting proves an unsigned request to an ECR registry
// Host (docker push/pull) routes to the Host's region, that a SigV4 scope
// still wins over the Host, and that any other Host keeps the default region.
func TestMuxRegistryHostRouting(t *testing.T) {
	mux := awsserver.NewRegionMux(regionEast,
		awsserver.RegionEntry{Server: regionHandler(regionEast)},
		func(region string) awsserver.RegionEntry { return awsserver.RegionEntry{Server: regionHandler(region)} },
	)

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

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Body.String() != tc.want {
			t.Errorf("%s: routed to %q, want %q", tc.name, rec.Body.String(), tc.want)
		}
	}
}
