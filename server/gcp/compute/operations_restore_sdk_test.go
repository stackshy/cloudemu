package compute_test

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/compute/v1"
	"google.golang.org/api/option"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func computeServiceOf(t *testing.T, p *gcp.Provider) *compute.Service {
	t.Helper()

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	svc, err := compute.NewService(t.Context(), option.WithEndpoint(ts.URL+"/compute/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	return svc
}

// poll gets op from the collection its self link names.
func poll(t *testing.T, svc *compute.Service, project string, op *compute.Operation) (*compute.Operation, error) {
	t.Helper()

	switch {
	case op.Zone != "":
		return svc.ZoneOperations.Get(project, op.Zone[strings.LastIndex(op.Zone, "/")+1:], op.Name).Context(t.Context()).Do()
	case op.Region != "":
		return svc.RegionOperations.Get(project, op.Region[strings.LastIndex(op.Region, "/")+1:], op.Name).Context(t.Context()).Do()
	default:
		return svc.GlobalOperations.Get(project, op.Name).Context(t.Context()).Do()
	}
}

// TestComputeOperationsAfterRestore: operations of the compute, networking and
// load balancing services are polled the same after a restore into a new
// provider, and the aggregated list still groups them by scope.
func TestComputeOperationsAfterRestore(t *testing.T) {
	const project = "demo"

	ctx := t.Context()
	src, dst := cloudemu.NewGCP(config.WithGCPProjects("demo")), cloudemu.NewGCP(config.WithGCPProjects("demo"))
	before := computeServiceOf(t, src)

	var made []*compute.Operation

	keep := func(op *compute.Operation, err error) {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		made = append(made, op)
	}

	keep(before.Networks.Insert(project, &compute.Network{Name: "net", ForceSendFields: []string{"AutoCreateSubnetworks"}}).Context(ctx).Do())
	keep(before.Subnetworks.Insert(project, "us-east1", &compute.Subnetwork{
		Name: "sub", Network: "global/networks/net", IpCidrRange: "10.1.0.0/24",
	}).Context(ctx).Do())
	keep(before.Disks.Insert(project, "us-east1-b", &compute.Disk{Name: "disk", SizeGb: 10}).Context(ctx).Do())
	keep(before.HealthChecks.Insert(project, &compute.HealthCheck{
		Name: "hc", Type: "TCP", TcpHealthCheck: &compute.TCPHealthCheck{Port: 80},
	}).Context(ctx).Do())
	keep(before.Disks.Delete(project, "us-east1-b", "disk").Context(ctx).Do())

	restoreInto(t, src, dst)

	after := computeServiceOf(t, dst)

	for _, want := range made {
		got, err := poll(t, after, project, want)
		if err != nil {
			t.Fatalf("operation %s on %s after the restore: %v", want.Name, want.TargetLink, err)
		}

		if got.Id != want.Id || got.InsertTime != want.InsertTime || got.OperationType != want.OperationType ||
			got.TargetId != want.TargetId || got.TargetId == 0 || path(got.TargetLink) != path(want.TargetLink) || got.Status != "DONE" {
			t.Errorf("operation after the restore = %+v, want %+v", got, want)
		}

		if _, err := poll(t, after, "other", want); err == nil {
			t.Errorf("operation %s is served in another project", want.Name)
		}
	}

	list, err := after.GlobalOperations.AggregatedList(project).Context(ctx).Do()
	if err != nil {
		t.Fatal(err)
	}

	for scope, want := range map[string]int{"global": 2, "regions/us-east1": 1, "zones/us-east1-b": 2} {
		if got := len(list.Items[scope].Operations); got != want {
			t.Errorf("%s has %d operations, want %d", scope, got, want)
		}
	}
}

// path is the part of a link after the host.
func path(link string) string {
	_, p, _ := strings.Cut(link, "/compute/v1/")

	return p
}

// TestComputeOperationTimesFollowClock: an operation carries the provider
// clock's time.
func TestComputeOperationTimesFollowClock(t *testing.T) {
	at := time.Date(2031, 2, 3, 4, 5, 6, 0, time.UTC)
	svc := computeServiceOf(t, cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithClock(config.NewFakeClock(at))))

	op, err := svc.Networks.Insert("demo", &compute.Network{Name: "net", AutoCreateSubnetworks: true}).Context(t.Context()).Do()
	if err != nil {
		t.Fatal(err)
	}

	for field, got := range map[string]string{"insertTime": op.InsertTime, "startTime": op.StartTime, "endTime": op.EndTime} {
		if want := at.Format(time.RFC3339Nano); got != want {
			t.Errorf("%s = %s, want %s", field, got, want)
		}
	}
}

func restoreInto(t *testing.T, src, dst *gcp.Provider) {
	t.Helper()

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Export(t.Context(), map[string]persist.Services{"gcp": from}, persist.Options{})
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Restore(t.Context(), snap, map[string]persist.Services{"gcp": to}); err != nil {
		t.Fatal(err)
	}
}
