package compute_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestZonesGet covers zones.get: Terraform's google_compute_instance resolves
// the zone via GET .../zones/{zone} before creating an instance, so the endpoint
// must return a live (status UP) compute#zone rather than 501.
func TestZonesGet(t *testing.T) {
	ts := newGCPTestServer(t)

	resp, err := ts.Client().Get(ts.URL + "/compute/v1/projects/" + testProject + "/zones/" + testZone)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		dump, _ := io.ReadAll(resp.Body)
		t.Fatalf("zones.get status=%d body=%s", resp.StatusCode, dump)
	}

	var got map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if got["kind"] != "compute#zone" {
		t.Errorf("kind=%v want compute#zone", got["kind"])
	}

	if got["name"] != testZone {
		t.Errorf("name=%v want %s", got["name"], testZone)
	}

	if got["status"] != "UP" {
		t.Errorf("status=%v want UP", got["status"])
	}

	region, _ := got["region"].(string)
	if !strings.HasSuffix(region, "/regions/us-central1") {
		t.Errorf("region=%s want .../regions/us-central1", region)
	}

	self, _ := got["selfLink"].(string)
	if !strings.HasSuffix(self, "/zones/"+testZone) {
		t.Errorf("selfLink=%s", self)
	}
}

// TestRegionsGet covers regions.get returning a live compute#region with a
// zones[] list.
func TestRegionsGet(t *testing.T) {
	ts := newGCPTestServer(t)

	resp, err := ts.Client().Get(ts.URL + "/compute/v1/projects/" + testProject + "/regions/us-central1")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		dump, _ := io.ReadAll(resp.Body)
		t.Fatalf("regions.get status=%d body=%s", resp.StatusCode, dump)
	}

	var got struct {
		Kind   string   `json:"kind"`
		Name   string   `json:"name"`
		Status string   `json:"status"`
		Zones  []string `json:"zones"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if got.Kind != "compute#region" || got.Name != "us-central1" || got.Status != "UP" {
		t.Errorf("region=%+v", got)
	}

	if len(got.Zones) == 0 {
		t.Errorf("region zones empty, want the region's zones listed")
	}
}

// TestDiskInsertUnquotedSizeGb reproduces the Terraform google provider's disk
// create: it marshals its request body from a map[string]interface{}, so sizeGb
// arrives as a BARE JSON number (20), not the quoted "20" the typed SDK sends. A
// strict `,string` decode rejected it with 400; the endpoint must accept either.
func TestDiskInsertUnquotedSizeGb(t *testing.T) {
	ts := newGCPTestServer(t)

	body := strings.NewReader(`{
		"name": "tf-disk",
		"sizeGb": 20,
		"type": "projects/p-1/zones/us-central1-a/diskTypes/pd-balanced"
	}`)

	resp, err := ts.Client().Post(ts.URL+zonesPath("/disks"), "application/json", body)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		dump, _ := io.ReadAll(resp.Body)
		t.Fatalf("disk insert (unquoted sizeGb) status=%d body=%s", resp.StatusCode, dump)
	}

	// Confirm the size round-tripped (not silently dropped to 0).
	get, err := ts.Client().Get(ts.URL + zonesPath("/disks/tf-disk"))
	if err != nil {
		t.Fatal(err)
	}
	defer get.Body.Close()

	var disk map[string]any
	if err := json.NewDecoder(get.Body).Decode(&disk); err != nil {
		t.Fatal(err)
	}

	if disk["sizeGb"] != "20" {
		t.Errorf("sizeGb=%v want \"20\"", disk["sizeGb"])
	}
}

// TestNoDefaultServiceAccount verifies that an instance created without a
// serviceAccounts block reads back none, as the compute API does. A synthesized
// default account makes Terraform plan a perpetual diff on service_account.
func TestNoDefaultServiceAccount(t *testing.T) {
	ts := newGCPTestServer(t)
	_ = insertInstance(t, ts, "vm-defsa")

	resp, err := ts.Client().Get(ts.URL + zonesPath("/instances/vm-defsa"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	var got struct {
		ServiceAccounts []struct {
			Email  string   `json:"email"`
			Scopes []string `json:"scopes"`
		} `json:"serviceAccounts"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}

	if len(got.ServiceAccounts) != 0 {
		t.Fatalf("serviceAccounts=%+v want none", got.ServiceAccounts)
	}
}

// TestGCEUnknownZoneRejected verifies that machineTypes.get/list and
// instances/disks/instanceGroupManagers list reject nonexistent zones (and
// regions for regional MIGs) with 404 notFound, matching diskTypes.get and
// zones.get.
func TestGCEUnknownZoneRejected(t *testing.T) {
	ts := newGCPTestServer(t)
	base := "/compute/v1/projects/" + testProject

	const badZone = "no-such-zone-a"
	const badRegion = "no-such-region"

	paths := []struct {
		path string
		want string
	}{
		{base + "/zones/" + badZone + "/machineTypes/e2-micro", "projects/" + testProject + "/zones/" + badZone},
		{base + "/zones/" + badZone + "/machineTypes", "projects/" + testProject + "/zones/" + badZone},
		{base + "/zones/" + badZone + "/instances", "projects/" + testProject + "/zones/" + badZone},
		{base + "/zones/" + badZone + "/disks", "projects/" + testProject + "/zones/" + badZone},
		{base + "/zones/" + badZone + "/instanceGroupManagers", "projects/" + testProject + "/zones/" + badZone},
		{base + "/regions/" + badRegion + "/instanceGroupManagers", "projects/" + testProject + "/regions/" + badRegion},
	}

	for _, tc := range paths {
		out := expectCode(t, ts, http.StatusNotFound, http.MethodGet, tc.path, "")
		if msg := errorMessage(out); !strings.Contains(msg, tc.want) {
			t.Errorf("GET %s: message=%q, want it to contain %q", tc.path, msg, tc.want)
		}
	}

	// Valid zone still returns 200 on each endpoint.
	for _, path := range []string{
		base + "/zones/" + testZone + "/machineTypes/e2-micro",
		base + "/zones/" + testZone + "/machineTypes",
		base + "/zones/" + testZone + "/instances",
		base + "/zones/" + testZone + "/disks",
		base + "/zones/" + testZone + "/instanceGroupManagers",
		base + "/regions/us-central1/instanceGroupManagers",
	} {
		expectCode(t, ts, http.StatusOK, http.MethodGet, path, "")
	}
}
