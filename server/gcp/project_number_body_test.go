package gcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/compute/v1"
	"google.golang.org/api/eventarc/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestProjectNumberInUserData keeps a number in a value that is not a reference
// to a Compute Engine resource.
func TestProjectNumberInUserData(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	svc, err := compute.NewService(context.Background(),
		option.WithEndpoint(ts.URL+"/compute/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	secret := "projects/" + cloud.ResourceManager.NumberForID("demo") + "/secrets/token"
	disk := "projects/" + cloud.ResourceManager.NumberForID("demo") + "/zones/us-central1-a/disks/x"

	if _, err := svc.Instances.Insert("demo", "us-central1-a", &compute.Instance{
		Name: "vm1", MachineType: "zones/us-central1-a/machineTypes/e2-micro",
		Metadata: &compute.Metadata{Items: []*compute.MetadataItems{{Key: "secret", Value: &secret}, {Key: "disk", Value: &disk}}},
	}).Do(); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Instances.Get("demo", "us-central1-a", "vm1").Do()
	if err != nil {
		t.Fatal(err)
	}

	if got.Metadata == nil || len(got.Metadata.Items) != 2 || *got.Metadata.Items[0].Value != secret ||
		*got.Metadata.Items[1].Value != disk {
		t.Errorf("metadata = %+v, want the secret name %q unchanged", got.Metadata, secret)
	}
}

// TestProjectNumberInReferences names a project by its number in the
// references inside request bodies.
func TestProjectNumberInReferences(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	number := cloud.ResourceManager.NumberForID("demo")
	p := "projects/" + number

	svc, err := compute.NewService(ctx, option.WithEndpoint(ts.URL+"/compute/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Networks.Insert(number, &compute.Network{Name: "net1"}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Firewalls.Insert(number, &compute.Firewall{
		Name: "fw1", Network: p + "/global/networks/net1", Allowed: []*compute.FirewallAllowed{{IPProtocol: "tcp"}},
	}).Do(); err != nil {
		t.Errorf("firewall: %v", err)
	}

	if fw, err := svc.Firewalls.Get("demo", "fw1").Do(); err != nil || !strings.HasSuffix(fw.Network, "/projects/demo/global/networks/net1") {
		t.Errorf("firewall network = %+v, %v; want net1", fw, err)
	}

	if _, err := svc.Disks.Insert(number, "us-central1-a", &compute.Disk{Name: "disk1", SizeGb: 10}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Images.Insert(number, &compute.Image{
		Name: "img1", SourceDisk: ts.URL + "/compute/v1/" + p + "/zones/us-central1-a/disks/disk1",
	}).Do(); err != nil {
		t.Errorf("image from a disk: %v", err)
	}

	if img, err := svc.Images.Get("demo", "img1").Do(); err != nil || img.DiskSizeGb != 10 ||
		!strings.HasSuffix(img.SourceDisk, "/projects/demo/zones/us-central1-a/disks/disk1") {
		t.Errorf("image = %+v, %v; want 10 GB from disk1", img, err)
	}

	resp, err := http.Post(ts.URL+"/v2/projects/demo/locations/us-central1/services?serviceId=svc", "application/json",
		strings.NewReader(`{"template":{"containers":[{"image":"gcr.io/demo/app"}]}}`))
	if err != nil {
		t.Fatal(err)
	}

	_ = resp.Body.Close()

	events, err := eventarc.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	loc := p + "/locations/us-central1"
	if _, err := events.Projects.Locations.Channels.Create(loc, &eventarc.Channel{}).ChannelId("chan1").Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := events.Projects.Locations.Triggers.Create(loc, &eventarc.Trigger{
		Channel:      loc + "/channels/chan1",
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "custom.event"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "svc", Region: "us-central1"}},
	}).TriggerId("trig1").Do(); err != nil {
		t.Errorf("trigger on a channel: %v", err)
	}

	trigger, err := events.Projects.Locations.Triggers.Get("projects/demo/locations/us-central1/triggers/trig1").Do()
	if err != nil || trigger.Channel != loc+"/channels/chan1" {
		t.Errorf("trigger = %+v, %v; want chan1", trigger, err)
	}
}

// TestProjectNumberKeepsTheBodySize sends a body that only fits the limit of its
// handler while its ampersands are not escaped.
func TestProjectNumberKeepsTheBodySize(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	const zone = "/compute/v1/projects/demo/zones/us-central1-a"

	if code, body := do(t, ts, http.MethodPost, zone+"/disks", `{"name":"disk1","sizeGb":"10"}`); code != http.StatusOK {
		t.Fatalf("create disk: %d %s", code, body)
	}

	script := strings.Repeat("&", 180_000)
	disk := "projects/" + cloud.ResourceManager.NumberForID("demo") + "/zones/us-central1-a/disks/disk1"

	code, body := do(t, ts, http.MethodPost, zone+"/instances", `{"name":"vm1","machineType":"zones/us-central1-a/machineTypes/e2-micro",`+
		`"disks":[{"boot":true,"source":"`+disk+`"}],"metadata":{"items":[{"key":"script","value":"`+script+`"}]}}`)
	if code != http.StatusOK {
		t.Fatalf("create instance: %d %.300s", code, body)
	}

	svc, err := compute.NewService(context.Background(), option.WithEndpoint(ts.URL+"/compute/v1/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	vm, err := svc.Instances.Get("demo", "us-central1-a", "vm1").Do()
	if err != nil || vm.Metadata == nil || len(vm.Metadata.Items) != 1 || *vm.Metadata.Items[0].Value != script {
		t.Errorf("the metadata of vm1 changed: %v", err)
	}
}
