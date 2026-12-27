package vpcaccess_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/option"
	vpcaccess "google.golang.org/api/vpcaccess/v1"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func newSDKClient(t *testing.T) (*vpcaccess.Service, string) {
	t.Helper()

	cloud := cloudemu.NewGCP()
	srv := gcpserver.NewFromProvider(cloud)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := vpcaccess.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("vpcaccess.NewService: %v", err)
	}

	// A connector needs a real compute network to attach to.
	post(t, ts.URL+"/compute/v1/projects/mock-project/global/networks", `{"name":"default","autoCreateSubnetworks":false}`)

	endpoints[svc] = ts.URL

	return svc, "mock-project"
}

// endpoints remembers each client's emulator URL for tests that also call
// the compute API.
var endpoints = map[*vpcaccess.Service]string{} //nolint:gochecknoglobals // test-only registry

func svcHost(t *testing.T, svc *vpcaccess.Service) string {
	t.Helper()

	return strings.TrimPrefix(endpoints[svc], "http://")
}

// post sends a JSON body to the emulator and fails the test on a non-200.
func post(t *testing.T, url, body string) {
	t.Helper()

	resp, err := http.Post(url, "application/json", strings.NewReader(body)) //nolint:gosec,noctx // local test server
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s: status %d", url, resp.StatusCode)
	}
}

// TestSDKConnectorLifecycle drives the full connector lifecycle through the real
// google.golang.org/api/vpcaccess client: create (LRO), poll, get, list, patch,
// delete. The create leaves min/max instances+throughput UNSET, and the test
// asserts the emulator fills the real API defaults and reports them stably, the
// exact behavior a Terraform plan needs to converge (those fields are computed).
func TestSDKConnectorLifecycle(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()
	parent := "projects/" + project + "/locations/us-central1"
	name := parent + "/connectors/conn"

	// A connector using the network + ip_cidr_range form (the network/subnet
	// oneof), leaving the numeric autoscaling fields unset.
	want := &vpcaccess.Connector{
		Network:     "default",
		IpCidrRange: "10.8.0.0/28",
	}

	op, err := svc.Projects.Locations.Connectors.Create(parent, want).
		ConnectorId("conn").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Connectors.Create: %v", err)
	}

	if !op.Done {
		t.Fatalf("create operation not done (would hang a Terraform apply)")
	}

	polled, err := svc.Projects.Locations.Operations.Get(op.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Operations.Get: %v", err)
	}

	if !polled.Done {
		t.Fatalf("polled operation not done")
	}

	got, err := svc.Projects.Locations.Connectors.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Connectors.Get: %v", err)
	}

	if got.Name != name {
		t.Fatalf("name = %q, want %q", got.Name, name)
	}

	if got.Network != "default" || got.IpCidrRange != "10.8.0.0/28" {
		t.Fatalf("network/ipCidrRange not round-tripped: %+v", got)
	}

	// Output-only state seeded READY so Terraform reconciles clean.
	if got.State != "READY" {
		t.Fatalf("state = %q, want READY", got.State)
	}

	// The classic drift point: computed numeric fields the client omitted must
	// come back filled with the real API defaults, identically on every read.
	if got.MinInstances != 2 || got.MaxInstances != 10 {
		t.Fatalf("instance defaults not filled: min=%d max=%d (want 2/10)", got.MinInstances, got.MaxInstances)
	}

	if got.MinThroughput != 200 || got.MaxThroughput != 1000 {
		t.Fatalf("throughput defaults not filled: min=%d max=%d (want 200/1000)", got.MinThroughput, got.MaxThroughput)
	}

	if got.MachineType != "e2-micro" {
		t.Fatalf("machineType default not filled: %q", got.MachineType)
	}

	// Stable across reads (no Terraform drift).
	second, err := svc.Projects.Locations.Connectors.Get(name).Do()
	if err != nil {
		t.Fatalf("second Get: %v", err)
	}

	if second.MinInstances != got.MinInstances || second.MaxInstances != got.MaxInstances ||
		second.MinThroughput != got.MinThroughput || second.MaxThroughput != got.MaxThroughput ||
		second.State != got.State {
		t.Fatalf("computed fields unstable across reads (drift): %+v vs %+v", got, second)
	}

	// List.
	list, err := svc.Projects.Locations.Connectors.List(parent).Do()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(list.Connectors) != 1 || !strings.HasSuffix(list.Connectors[0].Name, "/conn") {
		t.Fatalf("list = %+v", list.Connectors)
	}

	// Patch maxInstances via updateMask -> LRO, applied; network untouched.
	patchOp, err := svc.Projects.Locations.Connectors.Patch(name, &vpcaccess.Connector{
		MaxInstances: 5,
	}).UpdateMask("maxInstances").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Connectors.Patch: %v", err)
	}

	if !patchOp.Done {
		t.Fatalf("patch operation not done")
	}

	updated, err := svc.Projects.Locations.Connectors.Get(name).Do()
	if err != nil {
		t.Fatalf("Get after patch: %v", err)
	}

	if updated.MaxInstances != 5 {
		t.Fatalf("maxInstances after patch = %d, want 5", updated.MaxInstances)
	}

	if updated.Network != "default" {
		t.Fatalf("network mutated by masked patch: %q", updated.Network)
	}

	delOp, err := svc.Projects.Locations.Connectors.Delete(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Connectors.Delete: %v", err)
	}

	if !delOp.Done {
		t.Fatalf("delete operation not done")
	}

	if _, err := svc.Projects.Locations.Connectors.Get(name).Do(); err == nil {
		t.Fatalf("expected 404 after delete")
	}
}

// TestSDKConnectorSubnetForm verifies the subnet form of the network/subnet
// oneof round-trips (a connector houses in an existing subnet instead of
// network + ip_cidr_range).
func TestSDKConnectorSubnetForm(t *testing.T) {
	svc, project := newSDKClient(t)
	parent := "projects/" + project + "/locations/us-central1"
	name := parent + "/connectors/sub"

	want := &vpcaccess.Connector{
		Subnet: &vpcaccess.Subnet{Name: "conn-subnet", ProjectId: project},
	}

	if _, err := svc.Projects.Locations.Connectors.Create(parent, want).ConnectorId("sub").Do(); err != nil {
		t.Fatalf("Create (subnet form): %v", err)
	}

	got, err := svc.Projects.Locations.Connectors.Get(name).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Subnet == nil || got.Subnet.Name != "conn-subnet" || got.Subnet.ProjectId != project {
		t.Fatalf("subnet not round-tripped: %+v", got.Subnet)
	}

	// A subnet-form connector still fills the computed autoscaling defaults.
	if got.MinInstances != 2 || got.MaxInstances != 10 {
		t.Fatalf("instance defaults not filled on subnet form: %+v", got)
	}
}

func TestSDKConnectorNotFoundAndDuplicate(t *testing.T) {
	svc, project := newSDKClient(t)
	parent := "projects/" + project + "/locations/us-central1"

	if _, err := svc.Projects.Locations.Connectors.Get(parent + "/connectors/ghost").Do(); err == nil {
		t.Fatalf("expected NOT_FOUND")
	}

	c := &vpcaccess.Connector{Network: "default", IpCidrRange: "10.8.0.0/28"}

	if _, err := svc.Projects.Locations.Connectors.Create(parent, c).ConnectorId("dup").Do(); err != nil {
		t.Fatalf("first create: %v", err)
	}

	if _, err := svc.Projects.Locations.Connectors.Create(parent, c).ConnectorId("dup").Do(); err == nil {
		t.Fatalf("expected ALREADY_EXISTS on duplicate create")
	}
}

func TestSDKConnectorValidation(t *testing.T) {
	svc, project := newSDKClient(t)
	parent := "projects/" + project + "/locations/us-central1"

	create := func(id string, c *vpcaccess.Connector) error {
		_, err := svc.Projects.Locations.Connectors.Create(parent, c).ConnectorId(id).Do()
		return err
	}

	tests := []struct {
		name string
		id   string
		c    *vpcaccess.Connector
		code string
	}{
		{"bad id", "BadId_", &vpcaccess.Connector{Network: "default", IpCidrRange: "10.8.0.0/28"}, "400"},
		{"slash 27", "c27", &vpcaccess.Connector{Network: "default", IpCidrRange: "10.8.0.0/27"}, "400"},
		{"missing network", "c-nonet", &vpcaccess.Connector{Network: "ghost", IpCidrRange: "10.8.0.0/28"}, "404"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := create(tt.id, tt.c)
			if err == nil || !strings.Contains(err.Error(), "Error "+tt.code) {
				t.Fatalf("err = %v, want HTTP %s", err, tt.code)
			}
		})
	}

	if err := create("conn-a", &vpcaccess.Connector{Network: "default", IpCidrRange: "10.8.0.0/28"}); err != nil {
		t.Fatalf("valid create: %v", err)
	}

	if err := create("conn-b", &vpcaccess.Connector{Network: "default", IpCidrRange: "10.8.0.0/28"}); err == nil {
		t.Fatal("overlapping connector range was accepted")
	}
}

func TestSDKConnectorRangeOverlapsSubnetwork(t *testing.T) {
	svc, project := newSDKClient(t)
	parent := "projects/" + project + "/locations/us-central1"

	post(t, "http://"+svcHost(t, svc)+"/compute/v1/projects/"+project+"/regions/us-central1/subnetworks",
		`{"name":"sub","network":"global/networks/default","ipCidrRange":"10.20.0.0/24"}`)

	c := &vpcaccess.Connector{Network: "default", IpCidrRange: "10.20.0.0/28"}
	if _, err := svc.Projects.Locations.Connectors.Create(parent, c).ConnectorId("conn-x").Do(); err == nil {
		t.Fatal("a connector range inside a subnetwork range was accepted")
	}
}

// send makes one raw JSON request against the emulator of svc and returns the
// status and the body. It covers what the typed client cannot send.
func send(t *testing.T, svc *vpcaccess.Service, method, path, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, endpoints[svc]+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}

	return resp.StatusCode, string(raw)
}

// wantScaling reads a connector back and compares its instance counts and
// throughput.
func wantScaling(t *testing.T, svc *vpcaccess.Service, name string, minI, maxI, minT, maxT int64) {
	t.Helper()

	c, err := svc.Projects.Locations.Connectors.Get(name).Do()
	if err != nil {
		t.Fatalf("Get %s: %v", name, err)
	}

	if c.MinInstances != minI || c.MaxInstances != maxI || c.MinThroughput != minT || c.MaxThroughput != maxT {
		t.Fatalf("scaling = %d..%d instances, %d..%d Mbps, want %d..%d and %d..%d",
			c.MinInstances, c.MaxInstances, c.MinThroughput, c.MaxThroughput, minI, maxI, minT, maxT)
	}
}

// TestSDKConnectorScalingDefaults checks the documented defaults (2 to 10
// instances) and that instances and throughput always describe the same size.
func TestSDKConnectorScalingDefaults(t *testing.T) {
	svc, project := newSDKClient(t)
	parent := "projects/" + project + "/locations/us-central1"

	tests := []struct {
		id                     string
		c                      vpcaccess.Connector
		minI, maxI, minT, maxT int64
	}{
		{"omitted", vpcaccess.Connector{}, 2, 10, 200, 1000},
		{"instances", vpcaccess.Connector{MinInstances: 3, MaxInstances: 7}, 3, 7, 300, 700},
		{"throughput", vpcaccess.Connector{MinThroughput: 400, MaxThroughput: 800}, 4, 8, 400, 800},
		{"both", vpcaccess.Connector{MinInstances: 2, MaxInstances: 10, MinThroughput: 300, MaxThroughput: 500}, 2, 10, 200, 1000},
		{"one-side", vpcaccess.Connector{MaxInstances: 3}, 2, 3, 200, 300},
	}

	for i, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			c := tt.c
			c.Network, c.IpCidrRange = "default", fmt.Sprintf("10.8.%d.0/28", i)

			if _, err := svc.Projects.Locations.Connectors.Create(parent, &c).ConnectorId(tt.id).Do(); err != nil {
				t.Fatalf("Create: %v", err)
			}

			wantScaling(t, svc, parent+"/connectors/"+tt.id, tt.minI, tt.maxI, tt.minT, tt.maxT)
		})
	}
}
