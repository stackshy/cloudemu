package servicenetworking_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"google.golang.org/api/option"
	servicenetworking "google.golang.org/api/servicenetworking/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestConnectionSurvivesProviderRestore drives the real servicenetworking/v1
// client: a connection made before a provider snapshot lists the same from a
// server over the restored provider.
func TestConnectionSurvivesProviderRestore(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := servicenetworking.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	const (
		parent  = "services/servicenetworking.googleapis.com"
		network = "projects/demo/global/networks/kept"
	)

	if _, err := svc.Services.Connections.Create(parent, &servicenetworking.Connection{
		Network: network, ReservedPeeringRanges: []string{"r1"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("create: %v", err)
	}

	services, err := p.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persist.Export(ctx, services, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	fresh := cloudemu.NewGCP()
	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persist.Restore(ctx, freshServices, &ps); err != nil {
		t.Fatal(err)
	}

	rts := httptest.NewServer(gcpserver.NewFromProvider(fresh))
	t.Cleanup(rts.Close)

	rsvc, err := servicenetworking.NewService(ctx, option.WithEndpoint(rts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	list, err := rsvc.Services.Connections.List(parent).Network(network).Context(ctx).Do()
	if err != nil {
		t.Fatalf("list after restore: %v", err)
	}

	if len(list.Connections) != 1 || list.Connections[0].Network != network ||
		len(list.Connections[0].ReservedPeeringRanges) != 1 || list.Connections[0].Peering == "" {
		t.Fatalf("connections after restore = %+v, want the one connection", list.Connections)
	}
}
