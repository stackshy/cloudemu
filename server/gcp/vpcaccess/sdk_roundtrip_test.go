package vpcaccess_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

	// Patch minInstances via updateMask -> LRO, applied; network untouched.
	patchOp, err := svc.Projects.Locations.Connectors.Patch(name, &vpcaccess.Connector{
		MinInstances: 5,
	}).UpdateMask("minInstances").Context(ctx).Do()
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

	if updated.MinInstances != 5 {
		t.Fatalf("minInstances after patch = %d, want 5", updated.MinInstances)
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

	post(t, endpoints[svc]+"/compute/v1/projects/"+project+"/regions/us-central1/subnetworks",
		`{"name":"conn-subnet","network":"global/networks/default","ipCidrRange":"10.30.0.0/28"}`)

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

// TestConnectorCreateFieldValidation sends invalid field values and JSON types
// and checks each is refused by name, next to the valid forms at the limits.
func TestConnectorCreateFieldValidation(t *testing.T) {
	svc, project := newSDKClient(t)
	path := "/v1/projects/" + project + "/locations/us-central1/connectors?connectorId="

	tests := []struct {
		id     string
		fields string // added to a valid network and range
		want   string // part of the error message; empty for a valid request
	}{
		{"max-high", `"maxInstances":100`, "maxInstances"},
		{"max-low", `"maxInstances":2`, "maxInstances"},
		{"min-high", `"minInstances":10`, "minInstances"},
		{"min-low", `"minInstances":1`, "minInstances"},
		{"min-negative", `"minInstances":-1`, "minInstances"},
		{"min-not-below-max", `"minInstances":5,"maxInstances":3`, "lower than"},
		{"min-equals-max", `"minInstances":4,"maxInstances":4`, "lower than"},
		{"min-word", `"minInstances":"two"`, `(TYPE_INT32), "two"`},
		{"min-fraction", `"minInstances":2.5`, "(TYPE_INT32), 2.5"},
		{"min-hex-float", `"minInstances":"0x1p2"`, `(TYPE_INT32), "0x1p2"`},
		{"max-underscore", `"maxInstances":"1_0"`, `(TYPE_INT32), "1_0"`},
		{"min-tiny-frac-str", `"minInstances":"4.0000000000000001"`, `(TYPE_INT32), "4.0000000000000001"`},
		{"min-tiny-frac-num", `"minInstances":4.0000000000000001`, "(TYPE_INT32), 4.0000000000000001"},
		{"min-bool", `"minInstances":true`, "(TYPE_INT32), true"},
		{"duplicate-machine-alias", `"machineType":"f1-micro","machine_type":"bad"`, "Duplicate field"},
		{"tput-step", `"minThroughput":150`, "minThroughput"},
		{"tput-min-high", `"minThroughput":1000`, "minThroughput"},
		{"tput-max-high", `"maxThroughput":2000`, "maxThroughput"},
		{"tput-max-low", `"maxThroughput":200`, "maxThroughput"},
		{"tput-order", `"minThroughput":600,"maxThroughput":400`, "lower than"},
		{"machine", `"machineType":"nonexistent-machine-99"`, "nonexistent-machine-99"},
		{"machine-number", `"machineType":7`, "(TYPE_STRING), 7"},
		{"unknown-field", `"nonExistentField":"x"`, `Unknown name "nonExistentField"`},
		{"subnet-word", `"subnet":"sub"`, "'connector.subnet'"},
		{"ok-limits", `"minInstances":9,"maxInstances":10,"machineType":"e2-standard-4"`, ""},
		{"ok-numeric-string", `"minInstances":"3","maxInstances":4.0,"machineType":"f1-micro"`, ""},
		{"ok-snake-case", `"min_instances":4,"machine_type":"e2-micro"`, ""},
		{"ok-output-only", `"state":"ERROR","connectedProjects":["x"]`, ""},
	}

	for i, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			body := fmt.Sprintf(`{"network":"default","ipCidrRange":"10.9.%d.0/28",%s}`, i, tt.fields)
			wantAnswer(t, svc, http.MethodPost, path+tt.id, body, tt.want)
		})
	}

	name := "projects/" + project + "/locations/us-central1/connectors/"
	wantScaling(t, svc, name+"ok-numeric-string", 3, 4, 300, 400)
	wantScaling(t, svc, name+"ok-snake-case", 4, 10, 400, 1000)

	if c, err := svc.Projects.Locations.Connectors.Get(name + "ok-output-only").Do(); err != nil ||
		c.State != "READY" || len(c.ConnectedProjects) != 0 {
		t.Fatalf("output-only fields taken from the request: %+v, %v", c, err)
	}
}

// wantAnswer sends one request. An empty want expects success; otherwise a 400
// INVALID_ARGUMENT whose message contains want.
func wantAnswer(t *testing.T, svc *vpcaccess.Service, method, path, body, want string) {
	t.Helper()

	status, raw := send(t, svc, method, path, body)

	if want == "" {
		if status != http.StatusOK {
			t.Fatalf("%s %s: status %d, want 200: %s", path, body, status, raw)
		}

		return
	}

	var out struct {
		Error struct{ Message, Status string }
	}

	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}

	if status != http.StatusBadRequest || out.Error.Status != "INVALID_ARGUMENT" || !strings.Contains(out.Error.Message, want) {
		t.Fatalf("%s %s: status %d %s, want 400 INVALID_ARGUMENT naming %q", path, body, status, raw, want)
	}
}

// TestConnectorCreateRangeMustBeInternal checks a public range is refused and
// the internal ranges a VPC network takes are not.
func TestConnectorCreateRangeMustBeInternal(t *testing.T) {
	svc, project := newSDKClient(t)
	path := "/v1/projects/" + project + "/locations/us-central1/connectors?connectorId="

	for id, tt := range map[string]struct{ cidr, want string }{
		"public":     {"8.8.8.0/28", "8.8.8.0/28"},
		"beyond-172": {"172.32.0.0/28", "172.32.0.0/28"},
		"ipv6":       {"fd00::/28", "fd00::/28"},
		"ten":        {"10.100.0.0/28", ""},
		"one72":      {"172.31.0.0/28", ""},
		"one92":      {"192.168.4.0/28", ""},
		"shared":     {"100.64.0.0/28", ""},
	} {
		t.Run(id, func(t *testing.T) {
			wantAnswer(t, svc, http.MethodPost, path+id, `{"network":"default","ipCidrRange":"`+tt.cidr+`"}`, tt.want)
		})
	}
}

// TestConnectorCreateSubnetValidation checks a subnet connector needs an
// existing, unused /28 PRIVATE subnet of its region.
func TestConnectorCreateSubnetValidation(t *testing.T) {
	svc, project := newSDKClient(t)
	path := "/v1/projects/" + project + "/locations/us-central1/connectors?connectorId="

	subnet := func(owner, region, body string) {
		post(t, endpoints[svc]+"/compute/v1/projects/"+owner+"/regions/"+region+"/subnetworks", body)
	}

	subnet(project, "us-central1", `{"name":"good","network":"global/networks/default","ipCidrRange":"10.30.0.0/28"}`)
	subnet(project, "us-central1", `{"name":"shared-net","network":"global/networks/default","ipCidrRange":"10.30.1.0/28"}`)
	subnet(project, "us-central1", `{"name":"wide","network":"global/networks/default","ipCidrRange":"10.31.0.0/24"}`)
	subnet(project, "us-central1",
		`{"name":"psc","network":"global/networks/default","ipCidrRange":"10.32.0.0/28","purpose":"PRIVATE_SERVICE_CONNECT"}`)
	subnet(project, "europe-west1", `{"name":"elsewhere","network":"global/networks/default","ipCidrRange":"10.33.0.0/28"}`)
	post(t, endpoints[svc]+"/v1/projects", `{"projectId":"host-project"}`)
	post(t, endpoints[svc]+"/compute/v1/projects/host-project/global/networks", `{"name":"shared","autoCreateSubnetworks":false}`)
	subnet("host-project", "us-central1", `{"name":"good","network":"global/networks/shared","ipCidrRange":"10.30.0.0/28"}`)

	for _, tt := range []struct{ id, body, want string }{
		{"empty", `{"subnet":{}}`, "either a subnet"},
		{"null", `{"subnet":null}`, "either a subnet"},
		{"no-name", `{"subnet":{"projectId":"` + project + `"}}`, "subnet.name"},
		{"wide-24", `{"subnet":{"name":"wide"}}`, "/28"},
		{"psc", `{"subnet":{"name":"psc"}}`, "PRIVATE"},
		{"with-range", `{"network":"default","ipCidrRange":"10.41.0.0/28","subnet":{"name":"good"}}`, "ipCidrRange"},
		{"good", `{"subnet":{"name":"good","projectId":"` + project + `"}}`, ""},
		{"used", `{"subnet":{"name":"good"}}`, "already used"},
		{"used-wildcard-dash", `{"subnet":{"name":"good","projectId":"-"}}`, "wildcard"},
		{"used-wildcard-underscore", `{"subnet":{"name":"good","projectId":"_"}}`, "wildcard"},
		{"used-wildcard-snake", `{"subnet":{"name":"good","project_id":"-"}}`, "wildcard"},
		{"duplicate-project-alias", `{"subnet":{"name":"shared-net","projectId":"` + project + `","project_id":"other"}}`, "Duplicate field"},
		// gcloud fills network with "default" next to --subnet.
		{"gcloud-form", `{"network":"default","subnet":{"name":"shared-net"}}`, ""},
		{"host-project", `{"network":"no-such-net","subnet":{"name":"good","project_id":"host-project"}}`, ""},
		{"empty-subnet", `{"network":"default","ipCidrRange":"10.42.0.0/28","subnet":{}}`, ""},
	} {
		t.Run(tt.id, func(t *testing.T) {
			wantAnswer(t, svc, http.MethodPost, path+tt.id, tt.body, tt.want)
		})
	}

	for _, name := range []string{"no-such-subnet", "elsewhere"} {
		if status, raw := send(t, svc, http.MethodPost, path+"ghost", `{"subnet":{"name":"`+name+`"}}`); status != http.StatusNotFound ||
			!strings.Contains(raw, "regions/us-central1/subnetworks/"+name) {
			t.Fatalf("subnet %s: status %d %s, want 404 naming it", name, status, raw)
		}
	}
}

// patchFixture creates one range connector (4 to 8 instances) and one subnet
// connector, and returns the path prefix of their location.
func patchFixture(t *testing.T) (svc *vpcaccess.Service, parent string) {
	t.Helper()

	svc, project := newSDKClient(t)
	parent = "projects/" + project + "/locations/us-central1"

	post(t, endpoints[svc]+"/compute/v1/projects/"+project+"/regions/us-central1/subnetworks",
		`{"name":"sub-a","network":"global/networks/default","ipCidrRange":"10.30.0.0/28"}`)

	for id, c := range map[string]*vpcaccess.Connector{
		"conn": {Network: "default", IpCidrRange: "10.110.0.0/28", MinInstances: 4, MaxInstances: 8},
		"sub":  {Subnet: &vpcaccess.Subnet{Name: "sub-a", ProjectId: project}},
	} {
		if _, err := svc.Projects.Locations.Connectors.Create(parent, c).ConnectorId(id).Do(); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	return svc, parent
}

// TestConnectorPatchMask checks the update mask forms: camelCase, snake_case,
// "*", nested, output-only and unknown paths.
func TestConnectorPatchMask(t *testing.T) {
	for name, tt := range map[string]struct {
		id, mask, body, want string
		minI, maxI           int64
	}{
		"camel case":            {"conn", "maxInstances", `{"maxInstances":9}`, "", 4, 9},
		"snake case":            {"conn", "max_instances", `{"maxInstances":9}`, "", 4, 9},
		"snake case body":       {"conn", "maxInstances", `{"max_instances":9}`, "", 4, 9},
		"wildcard":              {"conn", "*", `{"minInstances":5,"maxInstances":9}`, "", 5, 9},
		"no mask":               {"conn", "", `{"maxInstances":9}`, "", 4, 9},
		"unmasked field":        {"conn", "maxInstances", `{"minInstances":7,"maxInstances":9}`, "", 4, 9},
		"throughput":            {"conn", "maxThroughput", `{"maxThroughput":900}`, "", 4, 9},
		"output only":           {"conn", "maxInstances,state,name,connectedProjects", `{"maxInstances":9}`, "", 4, 9},
		"only output only":      {"conn", "state", `{"state":"ERROR","maxInstances":9}`, "", 4, 8},
		"nested, same":          {"sub", "subnet.name", `{"subnet":{"name":"sub-a"}}`, "", 2, 10},
		"cleared to default":    {"sub", "minInstances,state", `{}`, "", 2, 10},
		"unknown":               {"conn", "nonExistentField", `{}`, "nonExistentField", 4, 8},
		"unknown, second":       {"conn", "maxInstances,bogus", `{"maxInstances":9}`, "bogus", 4, 8},
		"unknown nested":        {"sub", "subnet.region", `{}`, "subnet.region", 2, 10},
		"nested below a number": {"conn", "maxInstances.value", `{}`, "maxInstances.value", 4, 8},
		"wildcard and field":    {"conn", "*,maxInstances", `{"maxInstances":9}`, "*", 4, 8},
		"unknown body field":    {"conn", "", `{"nonExistentField":"hello"}`, "nonExistentField", 4, 8},
	} {
		t.Run(name, func(t *testing.T) {
			svc, parent := patchFixture(t)
			path := "/v1/" + parent + "/connectors/" + tt.id

			wantAnswer(t, svc, http.MethodPatch, path+"?updateMask="+url.QueryEscape(tt.mask), tt.body, tt.want)
			wantScaling(t, svc, parent+"/connectors/"+tt.id, tt.minI, tt.maxI, tt.minI*100, tt.maxI*100)

			c, err := svc.Projects.Locations.Connectors.Get(parent + "/connectors/" + tt.id).Do()
			if err != nil {
				t.Fatalf("Get: %v", err)
			}

			if c.State != "READY" || c.MachineType != "e2-micro" {
				t.Fatalf("state %q, machineType %q, want READY and e2-micro", c.State, c.MachineType)
			}

			if tt.id == "sub" && (c.Subnet == nil || c.Subnet.Name != "sub-a" || c.Subnet.ProjectId == "") {
				t.Fatalf("subnet changed: %+v", c.Subnet)
			}

			if _, raw := send(t, svc, http.MethodGet, path, ""); strings.Contains(raw, "nonExistentField") {
				t.Fatalf("unknown field stored: %s", raw)
			}
		})
	}
}

// TestConnectorPatchValidation checks a patch cannot change what is fixed at
// creation, store an invalid value or lower an instance count.
func TestConnectorPatchValidation(t *testing.T) {
	svc, parent := patchFixture(t)
	conn, sub := parent+"/connectors/conn", parent+"/connectors/sub"

	for _, tt := range []struct{ name, mask, body, want string }{
		{conn, "network", `{"network":"does-not-exist"}`, "connector.network"},
		{conn, "network", `{}`, "connector.network"},
		{conn, "ipCidrRange", `{"ipCidrRange":"10.111.0.0/28"}`, "connector.ipCidrRange"},
		{conn, "subnet", `{"subnet":{"name":"sub-a"}}`, "connector.subnet"},
		{conn, "", `{"network":"does-not-exist","maxInstances":9}`, "connector.network"},
		{sub, "subnet.name", `{"subnet":{"name":"other"}}`, "connector.subnet"},
		{sub, "subnet.projectId", `{"subnet":{"projectId":"other"}}`, "connector.subnet"},
		{conn, "minInstances", `{"minInstances":3}`, "Decreasing the number of instances"},
		{conn, "minInstances", `{}`, "Decreasing the number of instances"},
		{conn, "maxInstances", `{"maxInstances":7}`, "Decreasing the number of instances"},
		{conn, "maxThroughput", `{"maxThroughput":700}`, "Decreasing the number of instances"},
		{conn, "minInstances", `{"minInstances":8}`, "lower than"},
		{conn, "minInstances", `{"minInstances":99}`, "minInstances"},
		{conn, "maxInstances", `{"maxInstances":11}`, "maxInstances"},
		{conn, "maxInstances", `{"maxInstances":"ten"}`, "(TYPE_INT32)"},
		{conn, "minInstances", `{"minInstances":"0x1p2"}`, "(TYPE_INT32)"},
		{conn, "maxInstances", `{"maxInstances":"1_0"}`, "(TYPE_INT32)"},
		{conn, "minInstances", `{"minInstances":"4.0000000000000001"}`, "(TYPE_INT32)"},
		{conn, "minInstances", `{"minInstances":4.0000000000000001}`, "(TYPE_INT32)"},
		{conn, "machineType", `{"machineType":"f1-micro","machine_type":"bad"}`, "Duplicate field"},
		{sub, "subnet.projectId", `{"subnet":{"projectId":"mock-project","project_id":"other"}}`, "Duplicate field"},
		{conn, "machineType", `{"machineType":"bogus"}`, "bogus"},
	} {
		t.Run(tt.mask+tt.body, func(t *testing.T) {
			wantAnswer(t, svc, http.MethodPatch, "/v1/"+tt.name+"?updateMask="+tt.mask, tt.body, tt.want)
		})
	}

	wantScaling(t, svc, conn, 4, 8, 400, 800)

	// Valid: a read connector sent back with a new size and machine type.
	c, err := svc.Projects.Locations.Connectors.Get(conn).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	c.MaxInstances, c.MachineType = 10, "e2-standard-4"

	for _, mask := range []string{"", "*", "network,ipCidrRange,machineType,maxInstances"} {
		if _, err := svc.Projects.Locations.Connectors.Patch(conn, c).UpdateMask(mask).Do(); err != nil {
			t.Fatalf("Patch with mask %q: %v", mask, err)
		}
	}

	wantScaling(t, svc, conn, 4, 10, 400, 1000)

	// Valid: the same network sent as a full project resource path.
	project := strings.Split(parent, "/")[1]
	if _, err := svc.Projects.Locations.Connectors.Patch(conn, &vpcaccess.Connector{
		Network: "projects/" + project + "/global/networks/default",
	}).UpdateMask("network").Do(); err != nil {
		t.Fatalf("Patch with full network path: %v", err)
	}

	// Refused: the same network name under another project.
	wantAnswer(t, svc, http.MethodPatch, "/v1/"+conn+"?updateMask=network",
		`{"network":"projects/other/global/networks/default"}`, "connector.network")

	// Deterministic rejection of conflicting camelCase/snake_case aliases.
	for range 20 {
		wantAnswer(t, svc, http.MethodPatch, "/v1/"+conn+"?updateMask=machineType",
			`{"machineType":"f1-micro","machine_type":"bad"}`, "Duplicate field")
	}
}
