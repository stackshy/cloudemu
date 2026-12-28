package gcp_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const limitProject = "limit-proj"

// newLimitedServer serves a provider with chain in its interceptors. The clock
// moves one second before every request, which refills one token of a limiter
// that allows one request per second.
func newLimitedServer(t *testing.T, chain func(config.Clock) config.Interceptor) (*httptest.Server, *gcpprovider.Provider) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	p := cloudemu.NewGCP(config.WithClock(clock), config.WithGCPProjects(limitProject), config.WithInterceptors(chain(clock)))
	h := gcpserver.NewFromProvider(p)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clock.Advance(time.Second)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	return ts, p
}

func newComputeV1(t *testing.T, ts *httptest.Server) *compute.Service {
	t.Helper()

	svc, err := compute.NewService(context.Background(), option.WithEndpoint(ts.URL+"/compute/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

type computeStep struct {
	name string
	do   func() error
}

func insertSteps(svc *compute.Service) []computeStep {
	const network = "global/networks/n1"

	return []computeStep{
		{"network insert", func() error {
			_, err := svc.Networks.Insert(limitProject, &compute.Network{Name: "n1", ForceSendFields: []string{"AutoCreateSubnetworks"}}).Do()
			return err
		}},
		{"router insert", func() error {
			_, err := svc.Routers.Insert(limitProject, "us-central1", &compute.Router{Name: "rt", Network: network}).Do()
			return err
		}},
		{"route insert", func() error {
			_, err := svc.Routes.Insert(limitProject, &compute.Route{
				Name: "r1", Network: network, DestRange: "10.9.0.0/24", NextHopGateway: "global/gateways/default-internet-gateway",
			}).Do()

			return err
		}},
	}
}

// bodySteps are the calls that read the stored routers and routes.
func bodySteps(svc *compute.Service) []computeStep {
	return []computeStep{
		{"router get", func() error { _, err := svc.Routers.Get(limitProject, "us-central1", "rt").Do(); return err }},
		{"router list", func() error { _, err := svc.Routers.List(limitProject, "us-central1").Do(); return err }},
		{"router aggregated list", func() error { _, err := svc.Routers.AggregatedList(limitProject).Do(); return err }},
		{"router status", func() error {
			_, err := svc.Routers.GetRouterStatus(limitProject, "us-central1", "rt").Do()
			return err
		}},
		{"router patch", func() error {
			_, err := svc.Routers.Patch(limitProject, "us-central1", "rt", &compute.Router{Description: "d"}).Do()
			return err
		}},
		{"route get", func() error { _, err := svc.Routes.Get(limitProject, "r1").Do(); return err }},
		{"route list", func() error { _, err := svc.Routes.List(limitProject).Do(); return err }},
	}
}

func runSteps(t *testing.T, steps []computeStep) {
	t.Helper()

	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Errorf("%s: %v", s.name, err)
		}
	}
}

// TestRequestTakesOneTokenWithItsAuditEntry: the lookups of a router or route
// call and the audit entry of a write belong to the request, so they share its
// token of the rate limit and the entry is not lost.
func TestRequestTakesOneTokenWithItsAuditEntry(t *testing.T) {
	ts, p := newLimitedServer(t, func(c config.Clock) config.Interceptor { return ratelimit.New(1, 1, c) })
	svc := newComputeV1(t, ts)

	runSteps(t, insertSteps(svc))
	runSteps(t, bodySteps(svc))

	if status, body := do(t, ts, http.MethodPut, "/v1/projects/"+limitProject+"/topics/topic1", "{}"); status != http.StatusOK {
		t.Fatalf("topic create = %d %s", status, body)
	}

	entries, _, err := p.CloudLogging.Mock.ListEntries(context.Background(), &logdriver.ListEntriesRequest{
		ResourceNames: []string{"projects/" + limitProject}, Filter: `protoPayload.serviceName="pubsub.googleapis.com"`,
	})
	if err != nil || len(entries) != 1 {
		t.Fatalf("audit entries of the topic create = %v, %v; want one", entries, err)
	}
}

// TestRouterAndRouteLookupsKeepTheirError: a throttled lookup of a router or
// route answers 429, not a missing or an empty collection, and a network whose
// users cannot be listed is not deleted.
func TestRouterAndRouteLookupsKeepTheirError(t *testing.T) {
	inj := inject.NewInjector()
	ts, _ := newLimitedServer(t, func(config.Clock) config.Interceptor { return inj })
	svc := newComputeV1(t, ts)

	runSteps(t, insertSteps(svc))

	rules := []inject.Rule{
		{Operation: "GetGCPNetResource"}, {Operation: "ListGCPNetResources"},
		{Operation: "CheckNewRouterGCP"}, {Operation: "CheckNewRouteGCP"}, {Operation: "CheckNetworkUnusedGCP"},
	}
	for _, r := range rules {
		inj.Set(r, cerrors.New(cerrors.Throttled, "injected"), inject.Always{})
	}

	steps := append(bodySteps(svc), insertSteps(svc)[1:]...)
	steps = append(steps, computeStep{"network delete", func() error {
		_, err := svc.Networks.Delete(limitProject, "n1").Do()
		return err
	}})

	for _, s := range steps {
		var failure *googleapi.Error
		if err := s.do(); !errors.As(err, &failure) || failure.Code != http.StatusTooManyRequests {
			t.Errorf("%s = %v, want 429", s.name, err)
		}
	}

	for _, r := range rules {
		inj.Remove(r)
	}

	if _, err := svc.Networks.Get(limitProject, "n1").Do(); err != nil {
		t.Errorf("the network is gone: %v", err)
	}
}
