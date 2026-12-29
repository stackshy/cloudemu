package servicenetworking_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	servicenetworking "google.golang.org/api/servicenetworking/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	parent  = "services/servicenetworking.googleapis.com"
	network = "projects/demo/global/networks/kept"
)

// client serves p and returns the real servicenetworking/v1 client for it.
func client(t *testing.T, p *gcp.Provider) *servicenetworking.APIService {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := servicenetworking.NewService(t.Context(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

// restored is a fresh provider with the snapshot of p.
func restored(t *testing.T, p *gcp.Provider) *gcp.Provider {
	t.Helper()

	services, err := p.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persisttest.Save(t.Context(), services, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fresh := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(t.Context(), freshServices, ps); err != nil {
		t.Fatal(err)
	}

	return fresh
}

func connect(t *testing.T, svc *servicenetworking.APIService) *servicenetworking.Operation {
	t.Helper()

	op, err := svc.Services.Connections.Create(parent, &servicenetworking.Connection{
		Network: network, ReservedPeeringRanges: []string{"r1"},
	}).Context(t.Context()).Do()
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	return op
}

// TestConnectionSurvivesProviderRestore: a connection made before a provider
// snapshot lists the same from a server over the restored provider.
func TestConnectionSurvivesProviderRestore(t *testing.T) {
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	connect(t, client(t, p))

	list, err := client(t, restored(t, p)).Services.Connections.List(parent).Network(network).Context(t.Context()).Do()
	if err != nil {
		t.Fatalf("list after restore: %v", err)
	}

	if len(list.Connections) != 1 || list.Connections[0].Network != network ||
		len(list.Connections[0].ReservedPeeringRanges) != 1 || list.Connections[0].Peering == "" {
		t.Fatalf("connections after restore = %+v, want the one connection", list.Connections)
	}
}

// TestServiceNetworkingOperationAfterRestore: the operations of a create, a
// patch and a delete are polled from a server on the restored state, with the
// same answer.
func TestServiceNetworkingOperationAfterRestore(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	svc := client(t, p)

	created := connect(t, svc)

	patched, err := svc.Services.Connections.Patch(parent+"/connections/-", &servicenetworking.Connection{
		Network: network, ReservedPeeringRanges: []string{"r2"},
	}).UpdateMask("reservedPeeringRanges").Force(true).Context(ctx).Do()
	if err != nil {
		t.Fatalf("patch: %v", err)
	}

	deleted, err := svc.Services.Connections.DeleteConnection(parent+"/connections/servicenetworking-googleapis-com",
		&servicenetworking.DeleteConnectionRequest{ConsumerNetwork: network}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("delete: %v", err)
	}

	svc = client(t, restored(t, p))

	for _, want := range []*servicenetworking.Operation{created, patched, deleted} {
		got, err := svc.Operations.Get(want.Name).Context(ctx).Do()
		if err != nil || !got.Done || len(want.Response) == 0 || string(got.Response) != string(want.Response) {
			t.Errorf("poll of %s = %+v, %v; want %+v", want.Name, got, err, want)
		}
	}
}

// TestChaosReachesServiceNetworking: a wire call runs the provider's
// interceptors: an outage of the service fails it, and nothing is written.
func TestChaosReachesServiceNetworking(t *testing.T) {
	ctx := context.Background()
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	svc := client(t, cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithInterceptors(engine)))
	outage := engine.Apply(chaos.ServiceOutage("servicenetworking", time.Hour))

	_, err := svc.Services.Connections.Create(parent, &servicenetworking.Connection{Network: network}).Context(ctx).Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code < http.StatusInternalServerError {
		t.Fatalf("connect during an outage: %v, want a server error", err)
	}

	outage.Stop()

	list, err := svc.Services.Connections.List(parent).Network(network).Context(ctx).Do()
	if err != nil || len(list.Connections) != 0 {
		t.Fatalf("connections after the outage = %+v, %v; want none", list, err)
	}
}
