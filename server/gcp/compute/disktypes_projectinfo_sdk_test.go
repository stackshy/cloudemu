package compute_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/proto"
)

func httpDo(t *testing.T, method, url, body string) (int, string) {
	t.Helper()

	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(b)
}

func TestSDKDiskTypes(t *testing.T) {
	_, ts, ctx := newInstancesEnv(t)

	client, err := gcpcompute.NewDiskTypesRESTClient(ctx,
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	got, err := client.Get(ctx, &computepb.GetDiskTypeRequest{Project: testProject, Zone: testZone, DiskType: "pd-ssd"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.GetName() != "pd-ssd" || got.GetDefaultDiskSizeGb() != 100 || got.GetValidDiskSize() == "" ||
		!strings.HasSuffix(got.GetSelfLink(), "/zones/"+testZone+"/diskTypes/pd-ssd") ||
		!strings.HasSuffix(got.GetZone(), "/zones/"+testZone) || got.GetKind() != "compute#diskType" {
		t.Fatalf("unexpected disk type: %v", got)
	}

	names := map[string]bool{}
	it := client.List(ctx, &computepb.ListDiskTypesRequest{Project: testProject, Zone: testZone})

	for {
		d, err := it.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatal(err)
		}

		names[d.GetName()] = true
	}

	for _, n := range []string{"pd-standard", "pd-balanced", "pd-ssd", "pd-extreme", "hyperdisk-balanced",
		"hyperdisk-extreme", "hyperdisk-throughput", "local-ssd"} {
		if !names[n] {
			t.Errorf("zonal list missing %s", n)
		}
	}

	_, err = client.Get(ctx, &computepb.GetDiskTypeRequest{Project: testProject, Zone: testZone, DiskType: "nope"})
	if err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Fatalf("unknown type err = %v", err)
	}

	agg := client.AggregatedList(ctx, &computepb.AggregatedListDiskTypesRequest{
		Project: testProject, Filter: proto.String(`name = "pd-balanced"`),
	})
	scopes := 0

	for {
		p, err := agg.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatal(err)
		}

		if len(p.Value.GetDiskTypes()) > 0 {
			scopes++
		}
	}

	if scopes < 100 {
		t.Fatalf("aggregated scopes = %d, want zones and regions", scopes)
	}
}

func TestDiskTypesRegionalAndErrors(t *testing.T) {
	_, ts, _ := newInstancesEnv(t)
	base := ts.URL + "/compute/v1/projects/" + testProject

	code, body := httpDo(t, http.MethodGet, base+"/regions/us-central1/diskTypes", "")
	if code != http.StatusOK || strings.Contains(body, "pd-extreme") || !strings.Contains(body, `"region"`) {
		t.Fatalf("regional list = %d %s", code, body)
	}

	if code, _ = httpDo(t, http.MethodGet, base+"/regions/us-central1/diskTypes/pd-extreme", ""); code != http.StatusNotFound {
		t.Fatalf("regional pd-extreme = %d", code)
	}

	if code, _ = httpDo(t, http.MethodGet, base+"/regions/us-central1/diskTypes/pd-ssd", ""); code != http.StatusOK {
		t.Fatalf("regional pd-ssd = %d", code)
	}

	code, body = httpDo(t, http.MethodGet, base+"/global/diskTypes", "")
	if code != http.StatusNotFound || !strings.Contains(body, "projects/"+testProject+"/global/' was not found") {
		t.Fatalf("global list = %d %s", code, body)
	}

	if code, _ = httpDo(t, http.MethodGet, base+"/zones/mars-1-a/diskTypes", ""); code != http.StatusNotFound {
		t.Fatalf("unknown zone = %d", code)
	}

	if code, _ = httpDo(t, http.MethodDelete, base+"/zones/"+testZone+"/diskTypes/pd-ssd", ""); code != http.StatusNotImplemented {
		t.Fatalf("delete = %d", code)
	}

	code, body = httpDo(t, http.MethodGet, base+"/zones/"+testZone+"/diskTypes?maxResults=3", "")
	if code != http.StatusOK || !strings.Contains(body, "nextPageToken") {
		t.Fatalf("paging = %d %s", code, body)
	}
}

func TestSDKDiskTypeLinkResolves(t *testing.T) {
	client, ts, ctx := newInstancesEnv(t)
	disks := newDisksSDKClient(t, ts)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name:        ptrStr("dt-vm"),
		MachineType: ptrStr("zones/" + testZone + "/machineTypes/n1-standard-1"),
		Disks: []*computepb.AttachedDisk{{
			Boot: ptrBool(true), AutoDelete: ptrBool(true),
			InitializeParams: &computepb.AttachedDiskInitializeParams{
				SourceImage: ptrStr("projects/debian-cloud/global/images/family/debian-12"),
				DiskType:    ptrStr("zones/" + testZone + "/diskTypes/pd-ssd"),
			},
		}},
	})

	d, err := disks.Get(ctx, &computepb.GetDiskRequest{Project: testProject, Zone: testZone, Disk: "dt-vm"})
	if err != nil {
		t.Fatal(err)
	}

	link := strings.TrimPrefix(d.GetType(), ts.URL)

	if code, _ := httpDo(t, http.MethodGet, ts.URL+link, ""); code != http.StatusOK {
		t.Fatalf("disk type link %s = %d", link, code)
	}
}

func projectsClient(t *testing.T, ts *httptest.Server) *gcpcompute.ProjectsClient {
	t.Helper()

	c, err := gcpcompute.NewProjectsRESTClient(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

func TestSDKProjectInfoAndCommonMetadata(t *testing.T) {
	_, ts, ctx := newInstancesEnv(t)
	c := projectsClient(t, ts)

	p, err := c.Get(ctx, &computepb.GetProjectRequest{Project: testProject})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if p.GetName() != testProject || p.GetDefaultNetworkTier() != "PREMIUM" ||
		p.GetDefaultServiceAccount() != "123456789012-compute@developer.gserviceaccount.com" ||
		p.GetCommonInstanceMetadata().GetFingerprint() == "" || p.GetXpnProjectStatus() == "" ||
		len(p.GetQuotas()) == 0 || p.GetUsageExportLocation() != nil || p.GetKind() != "compute#project" {
		t.Fatalf("unexpected project: %v", p)
	}

	fp := p.GetCommonInstanceMetadata().GetFingerprint()
	req := &computepb.SetCommonInstanceMetadataProjectRequest{
		Project: testProject,
		MetadataResource: &computepb.Metadata{
			Fingerprint: &fp,
			Items:       []*computepb.Items{{Key: ptrStr("ssh-keys"), Value: ptrStr("u:key")}},
		},
	}

	op, err := c.SetCommonInstanceMetadata(ctx, req)
	if err != nil {
		t.Fatalf("SetCommonInstanceMetadata: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("wait: %v", err)
	}

	p2, _ := c.Get(ctx, &computepb.GetProjectRequest{Project: testProject})
	if len(p2.GetCommonInstanceMetadata().GetItems()) != 1 || p2.GetCommonInstanceMetadata().GetFingerprint() == fp {
		t.Fatalf("metadata not persisted: %v", p2.GetCommonInstanceMetadata())
	}

	// The old fingerprint is now stale: real GCP answers 412 conditionNotMet.
	_, err = c.SetCommonInstanceMetadata(ctx, req)
	if err == nil || !strings.Contains(err.Error(), "412") {
		t.Fatalf("stale fingerprint err = %v, want 412", err)
	}
}

func TestProjectNetworkTierAndRawErrors(t *testing.T) {
	_, ts, _ := newInstancesEnv(t)
	base := ts.URL + "/compute/v1/projects/" + testProject

	if code, _ := httpDo(t, http.MethodPost, base+"/setDefaultNetworkTier", `{"networkTier":"STANDARD"}`); code != http.StatusOK {
		t.Fatalf("setDefaultNetworkTier = %d", code)
	}

	_, body := httpDo(t, http.MethodGet, base, "")

	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil || got["defaultNetworkTier"] != "STANDARD" {
		t.Fatalf("tier not persisted: %s", body)
	}

	if code, _ := httpDo(t, http.MethodPost, base+"/setDefaultNetworkTier", `{"networkTier":"BAD"}`); code != http.StatusBadRequest {
		t.Fatalf("bad tier = %d", code)
	}

	if code, _ := httpDo(t, http.MethodDelete, base, ""); code != http.StatusNotImplemented {
		t.Fatalf("delete project = %d", code)
	}

	if code, _ := httpDo(t, http.MethodPost, base+"/setCommonInstanceMetadata", `{`); code != http.StatusBadRequest {
		t.Fatalf("bad body = %d", code)
	}
}

func TestSDKSuspendResumeAndAutoDelete(t *testing.T) {
	client, ts, ctx := newInstancesEnv(t)
	disks := newDisksSDKClient(t, ts)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name:        ptrStr("sr-vm"),
		MachineType: ptrStr("zones/" + testZone + "/machineTypes/n1-standard-1"),
		Disks: []*computepb.AttachedDisk{{
			Boot: ptrBool(true), AutoDelete: ptrBool(true), DeviceName: ptrStr("boot"),
			InitializeParams: &computepb.AttachedDiskInitializeParams{
				SourceImage: ptrStr("projects/debian-cloud/global/images/family/debian-12"),
			},
		}},
	})

	status := func() string {
		i, err := client.Get(ctx, &computepb.GetInstanceRequest{Project: testProject, Zone: testZone, Instance: "sr-vm"})
		if err != nil {
			t.Fatal(err)
		}

		return i.GetStatus()
	}
	base := ts.URL + "/compute/v1/projects/" + testProject + "/zones/" + testZone + "/instances/sr-vm"

	if code, _ := httpDo(t, http.MethodPost, base+"/resume", ""); code != http.StatusBadRequest {
		t.Fatalf("resume RUNNING = %d, want 400", code)
	}

	if code, _ := httpDo(t, http.MethodPost, base+"/suspend", ""); code != http.StatusOK || status() != "SUSPENDED" {
		t.Fatalf("suspend: status=%s", status())
	}

	if code, _ := httpDo(t, http.MethodPost, base+"/suspend", ""); code != http.StatusBadRequest {
		t.Fatalf("suspend SUSPENDED = %d, want 400", code)
	}

	if code, _ := httpDo(t, http.MethodPost, base+"/resume", ""); code != http.StatusOK || status() != "RUNNING" {
		t.Fatalf("resume: status=%s", status())
	}

	// setDiskAutoDelete: error paths, then flip off and confirm the disk survives delete.
	if code, _ := httpDo(t, http.MethodPost, base+"/setDiskAutoDelete?autoDelete=false&deviceName=nope", ""); code != http.StatusBadRequest {
		t.Fatalf("unknown deviceName = %d, want 400", code)
	}

	if code, _ := httpDo(t, http.MethodPost, base+"/setDiskAutoDelete?deviceName=boot", ""); code != http.StatusBadRequest {
		t.Fatalf("missing autoDelete = %d, want 400", code)
	}

	if code, _ := httpDo(t, http.MethodPost, base+"/setDiskAutoDelete?autoDelete=false&deviceName=boot", ""); code != http.StatusOK {
		t.Fatalf("setDiskAutoDelete = %d", code)
	}

	i, _ := client.Get(ctx, &computepb.GetInstanceRequest{Project: testProject, Zone: testZone, Instance: "sr-vm"})
	if i.GetDisks()[0].GetAutoDelete() {
		t.Fatal("instance disks[] still reports autoDelete=true")
	}

	op, err := client.Delete(ctx, &computepb.DeleteInstanceRequest{Project: testProject, Zone: testZone, Instance: "sr-vm"})
	if err != nil {
		t.Fatal(err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := disks.Get(ctx, &computepb.GetDiskRequest{Project: testProject, Zone: testZone, Disk: "sr-vm"}); err != nil {
		t.Fatalf("boot disk with autoDelete=false should survive instance delete: %v", err)
	}
}
