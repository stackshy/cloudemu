package compute_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

func templateClients(t *testing.T, ts *httptest.Server) (*gcpcompute.InstanceTemplatesClient, *gcpcompute.RegionInstanceTemplatesClient) {
	t.Helper()

	ctx := context.Background()
	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client())}

	global, err := gcpcompute.NewInstanceTemplatesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("NewInstanceTemplatesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = global.Close() })

	regional, err := gcpcompute.NewRegionInstanceTemplatesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("NewRegionInstanceTemplatesRESTClient: %v", err)
	}

	t.Cleanup(func() { _ = regional.Close() })

	return global, regional
}

func templateBody(name, machine string) *computepb.InstanceTemplate {
	return &computepb.InstanceTemplate{
		Name:        ptrStr(name),
		Description: ptrStr("template " + name),
		Properties: &computepb.InstanceProperties{
			MachineType: ptrStr(machine),
			Labels:      map[string]string{"env": "test"},
			Disks: []*computepb.AttachedDisk{{
				Boot:       ptrBool(true),
				AutoDelete: ptrBool(true),
				InitializeParams: &computepb.AttachedDiskInitializeParams{
					SourceImage: ptrStr("projects/debian-cloud/global/images/family/debian-12"),
				},
			}},
			NetworkInterfaces: []*computepb.NetworkInterface{{Network: ptrStr("global/networks/default")}},
		},
	}
}

// mustInsertTemplate creates a global template and returns its self-link.
func mustInsertTemplate(t *testing.T, ts *httptest.Server, name string) string {
	t.Helper()

	global, _ := templateClients(t, ts)
	ctx := context.Background()

	op, err := global.Insert(ctx, &computepb.InsertInstanceTemplateRequest{
		Project: testProject, InstanceTemplateResource: templateBody(name, "e2-medium"),
	})
	if err != nil {
		t.Fatalf("template Insert %s: %v", name, err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("template Insert wait: %v", err)
	}

	got, err := global.Get(ctx, &computepb.GetInstanceTemplateRequest{Project: testProject, InstanceTemplate: name})
	if err != nil {
		t.Fatalf("template Get %s: %v", name, err)
	}

	return got.GetSelfLink()
}

func aggregatedTemplateCounts(t *testing.T, global *gcpcompute.InstanceTemplatesClient) map[string]int {
	t.Helper()

	counts := map[string]int{}
	agg := global.AggregatedList(context.Background(), &computepb.AggregatedListInstanceTemplatesRequest{Project: testProject})

	for {
		pair, err := agg.Next()
		if err == iterator.Done {
			return counts
		}

		if err != nil {
			t.Fatalf("AggregatedList: %v", err)
		}

		counts[pair.Key] += len(pair.Value.GetInstanceTemplates())
	}
}

// TestSDKGlobalInstanceTemplateLifecycle drives insert, get, list,
// aggregatedList, duplicate, not found and delete with the real Go client.
func TestSDKGlobalInstanceTemplateLifecycle(t *testing.T) {
	ts := newGCPTestServer(t)
	global, _ := templateClients(t, ts)
	ctx := context.Background()

	link := mustInsertTemplate(t, ts, "tmpl-a")
	if !strings.HasSuffix(link, "/projects/"+testProject+"/global/instanceTemplates/tmpl-a") {
		t.Fatalf("selfLink = %q", link)
	}

	got, err := global.Get(ctx, &computepb.GetInstanceTemplateRequest{Project: testProject, InstanceTemplate: "tmpl-a"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.GetKind() != "compute#instanceTemplate" || got.GetId() == 0 || got.GetCreationTimestamp() == "" ||
		got.GetDescription() != "template tmpl-a" || got.GetProperties().GetMachineType() != "e2-medium" ||
		got.GetProperties().GetLabels()["env"] != "test" || !got.GetProperties().GetDisks()[0].GetAutoDelete() {
		t.Fatalf("template read: %+v", got)
	}

	_, err = global.Insert(ctx, &computepb.InsertInstanceTemplateRequest{
		Project: testProject, InstanceTemplateResource: templateBody("tmpl-a", "e2-small"),
	})
	if err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("duplicate insert: want 409, got %v", err)
	}

	mustInsertTemplate(t, ts, "tmpl-b")

	it := global.List(ctx, &computepb.ListInstanceTemplatesRequest{Project: testProject})

	var names []string

	for {
		item, err := it.Next()
		if err == iterator.Done {
			break
		}

		if err != nil {
			t.Fatalf("List: %v", err)
		}

		names = append(names, item.GetName())
	}

	if len(names) != 2 || names[0] != "tmpl-a" || names[1] != "tmpl-b" {
		t.Fatalf("List names = %v", names)
	}

	if counts := aggregatedTemplateCounts(t, global); len(counts) != 1 || counts["global"] != 2 {
		t.Fatalf("aggregated scopes = %v", counts)
	}

	if _, err := global.Get(ctx, &computepb.GetInstanceTemplateRequest{Project: testProject, InstanceTemplate: "nope"}); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Fatalf("Get missing: want 404, got %v", err)
	}

	if _, err := global.Delete(ctx, &computepb.DeleteInstanceTemplateRequest{Project: testProject, InstanceTemplate: "nope"}); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Fatalf("Delete missing: want 404, got %v", err)
	}

	op, err := global.Delete(ctx, &computepb.DeleteInstanceTemplateRequest{Project: testProject, InstanceTemplate: "tmpl-a"})
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("Delete wait: %v", err)
	}

	if _, err := global.Get(ctx, &computepb.GetInstanceTemplateRequest{Project: testProject, InstanceTemplate: "tmpl-a"}); err == nil {
		t.Fatal("Get after delete: want 404")
	}
}

// TestSDKRegionalInstanceTemplateLifecycle proves regional templates are a
// separate namespace from global ones, and show up in aggregatedList.
func TestSDKRegionalInstanceTemplateLifecycle(t *testing.T) {
	ts := newGCPTestServer(t)
	global, regional := templateClients(t, ts)
	ctx := context.Background()

	const region = "us-central1"

	mustInsertTemplate(t, ts, "shared")

	op, err := regional.Insert(ctx, &computepb.InsertRegionInstanceTemplateRequest{
		Project: testProject, Region: region, InstanceTemplateResource: templateBody("shared", "e2-small"),
	})
	if err != nil {
		t.Fatalf("regional Insert (same name as global): %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("regional Insert wait: %v", err)
	}

	if _, err := regional.Insert(ctx, &computepb.InsertRegionInstanceTemplateRequest{
		Project: testProject, Region: region, InstanceTemplateResource: templateBody("shared", "e2-small"),
	}); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("regional duplicate: want 409, got %v", err)
	}

	got, err := regional.Get(ctx, &computepb.GetRegionInstanceTemplateRequest{Project: testProject, Region: region, InstanceTemplate: "shared"})
	if err != nil {
		t.Fatalf("regional Get: %v", err)
	}

	if got.GetProperties().GetMachineType() != "e2-small" ||
		!strings.HasSuffix(got.GetSelfLink(), "/regions/"+region+"/instanceTemplates/shared") ||
		!strings.HasSuffix(got.GetRegion(), "/regions/"+region) {
		t.Fatalf("regional template read: link=%q region=%q props=%+v", got.GetSelfLink(), got.GetRegion(), got.GetProperties())
	}

	if _, err := regional.Get(ctx, &computepb.GetRegionInstanceTemplateRequest{
		Project: testProject, Region: "europe-west1", InstanceTemplate: "shared",
	}); err == nil {
		t.Fatal("Get in another region: want 404")
	}

	it := regional.List(ctx, &computepb.ListRegionInstanceTemplatesRequest{Project: testProject, Region: region})
	if item, err := it.Next(); err != nil || item.GetName() != "shared" {
		t.Fatalf("regional List first = %q, %v", item.GetName(), err)
	}

	if counts := aggregatedTemplateCounts(t, global); counts["global"] != 1 || counts["regions/"+region] != 1 {
		t.Fatalf("aggregated scopes = %v", counts)
	}

	dop, err := regional.Delete(ctx, &computepb.DeleteRegionInstanceTemplateRequest{
		Project: testProject, Region: region, InstanceTemplate: "shared",
	})
	if err != nil {
		t.Fatalf("regional Delete: %v", err)
	}

	if err := dop.Wait(ctx); err != nil {
		t.Fatalf("regional Delete wait: %v", err)
	}

	if _, err := global.Get(ctx, &computepb.GetInstanceTemplateRequest{Project: testProject, InstanceTemplate: "shared"}); err != nil {
		t.Fatalf("global template must survive a regional delete: %v", err)
	}
}

// TestSDKMIGInstanceTemplateReference proves a MIG insert needs an existing
// template, echoes self-links, and pins the template against deletion with
// GCP's resourceInUseByAnotherResource.
func TestSDKMIGInstanceTemplateReference(t *testing.T) {
	ts := newGCPTestServer(t)
	global, regional := templateClients(t, ts)
	migs := newMIGSDKClient(t, ts)
	ctx := context.Background()

	insert := func(name, tmpl string) error {
		_, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
			Project: testProject, Zone: testZone,
			InstanceGroupManagerResource: &computepb.InstanceGroupManager{
				Name: ptrStr(name), TargetSize: ptrInt32(1), InstanceTemplate: ptrStr(tmpl),
			},
		})

		return err
	}

	if err := insert("mig-missing", "projects/"+testProject+"/global/instanceTemplates/ghost"); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Fatalf("MIG with missing template: want 404, got %v", err)
	}

	if err := insert("mig-bare-missing", "ghost"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("MIG with missing bare template: want 404, got %v", err)
	}

	if _, err := migs.Get(ctx, &computepb.GetInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone, InstanceGroupManager: "mig-missing",
	}); err == nil {
		t.Fatal("rejected MIG must not exist")
	}

	if _, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone,
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{Name: ptrStr("mig-none"), TargetSize: ptrInt32(1)},
	}); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("MIG with no template: want 400, got %v", err)
	}

	link := mustInsertTemplate(t, ts, "web")

	// A bare name is accepted (as GCP resolves it) and read back as a self-link.
	if err := insert("mig-ok", "web"); err != nil {
		t.Fatalf("MIG insert: %v", err)
	}

	mig, err := migs.Get(ctx, &computepb.GetInstanceGroupManagerRequest{Project: testProject, Zone: testZone, InstanceGroupManager: "mig-ok"})
	if err != nil {
		t.Fatalf("MIG Get: %v", err)
	}

	if mig.GetInstanceTemplate() != link {
		t.Fatalf("instanceTemplate = %q, want %q", mig.GetInstanceTemplate(), link)
	}

	_, err = global.Delete(ctx, &computepb.DeleteInstanceTemplateRequest{Project: testProject, InstanceTemplate: "web"})

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 400 || len(gerr.Errors) == 0 || gerr.Errors[0].Reason != "resourceInUseByAnotherResource" ||
		!strings.Contains(gerr.Message, "projects/"+testProject+"/global/instanceTemplates/web") ||
		!strings.Contains(gerr.Message, "instanceGroupManagers/mig-ok") {
		t.Fatalf("delete template in use: want 400 resourceInUseByAnotherResource naming the MIG, got %v", err)
	}

	rop, err := regional.Insert(ctx, &computepb.InsertRegionInstanceTemplateRequest{
		Project: testProject, Region: "us-central1", InstanceTemplateResource: templateBody("web", "e2-small"),
	})
	if err != nil {
		t.Fatalf("regional Insert: %v", err)
	}

	if err := rop.Wait(ctx); err != nil {
		t.Fatalf("regional Insert wait: %v", err)
	}

	// The regional template of the same name is not used by the zonal MIG.
	if _, err := regional.Delete(ctx, &computepb.DeleteRegionInstanceTemplateRequest{
		Project: testProject, Region: "us-central1", InstanceTemplate: "web",
	}); err != nil {
		t.Fatalf("regional template of the same name is unused, delete: %v", err)
	}

	dop, err := migs.Delete(ctx, &computepb.DeleteInstanceGroupManagerRequest{Project: testProject, Zone: testZone, InstanceGroupManager: "mig-ok"})
	if err != nil {
		t.Fatalf("MIG Delete: %v", err)
	}

	if err := dop.Wait(ctx); err != nil {
		t.Fatalf("MIG Delete wait: %v", err)
	}

	if _, err := global.Delete(ctx, &computepb.DeleteInstanceTemplateRequest{Project: testProject, InstanceTemplate: "web"}); err != nil {
		t.Fatalf("delete template after MIG gone: %v", err)
	}
}

// TestSDKInstanceTemplateAndMIGValidation checks that instance template and
// managed instance group inserts reject invalid RFC 1035 names (400) and
// unknown zones/regions (404), while valid scopes and names still succeed.
func TestSDKInstanceTemplateAndMIGValidation(t *testing.T) {
	ts := newGCPTestServer(t)
	global, regional := templateClients(t, ts)
	migs := newMIGSDKClient(t, ts)
	ctx := t.Context()

	if _, err := global.Insert(ctx, &computepb.InsertInstanceTemplateRequest{
		Project: testProject, InstanceTemplateResource: templateBody("BAD_TMPL!", "e2-micro"),
	}); err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "BAD_TMPL!") {
		t.Errorf("global template BAD_TMPL!: err=%v, want 400 naming BAD_TMPL!", err)
	}

	if _, err := regional.Insert(ctx, &computepb.InsertRegionInstanceTemplateRequest{
		Project: testProject, Region: "fake-region-1", InstanceTemplateResource: templateBody("BAD_TMPL!", "e2-micro"),
	}); err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "fake-region-1") {
		t.Errorf("regional template fake-region-1: err=%v, want 404 naming fake-region-1", err)
	}

	if _, err := regional.Insert(ctx, &computepb.InsertRegionInstanceTemplateRequest{
		Project: testProject, Region: "us-central1", InstanceTemplateResource: templateBody("BAD_TMPL!", "e2-micro"),
	}); err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "BAD_TMPL!") {
		t.Errorf("regional template BAD_TMPL!: err=%v, want 400 naming BAD_TMPL!", err)
	}

	link := mustInsertTemplate(t, ts, "valid-tmpl-1")

	if _, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: "fake-zone-a",
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Name: ptrStr("BAD_MIG!"), InstanceTemplate: ptrStr(link), TargetSize: ptrInt32(1),
		},
	}); err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "fake-zone-a") {
		t.Errorf("zonal MIG fake-zone-a: err=%v, want 404 naming fake-zone-a", err)
	}

	if _, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone,
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Name: ptrStr("BAD_MIG!"), InstanceTemplate: ptrStr(link), TargetSize: ptrInt32(1),
		},
	}); err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "BAD_MIG!") {
		t.Errorf("zonal MIG BAD_MIG!: err=%v, want 400 naming BAD_MIG!", err)
	}

	op, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone,
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Name: ptrStr("valid-mig-1"), InstanceTemplate: ptrStr(link), TargetSize: ptrInt32(1),
		},
	})
	if err != nil {
		t.Fatalf("valid MIG insert: %v", err)
	}

	if err := op.Wait(ctx); err != nil {
		t.Fatalf("valid MIG insert wait: %v", err)
	}

	out := expectCode(t, ts, 404, "POST", "/compute/v1/projects/"+testProject+"/regions/fake-region-1/instanceGroupManagers",
		`{"name":"valid-rmig-1","instanceTemplate":"global/instanceTemplates/valid-tmpl-1","targetSize":1}`)
	if msg := errorMessage(out); !strings.Contains(msg, "fake-region-1") {
		t.Errorf("regional MIG fake-region-1 message=%q, want fake-region-1", msg)
	}

	// Published AI zones must be accepted; fabricated AI zones must 404.
	for _, aiZone := range []string{"us-central1-ai1a", "europe-west4-ai1a"} {
		aiOp, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
			Project: testProject, Zone: aiZone,
			InstanceGroupManagerResource: &computepb.InstanceGroupManager{
				Name: ptrStr("valid-ai-mig"), InstanceTemplate: ptrStr(link), TargetSize: ptrInt32(1),
			},
		})
		if err != nil {
			t.Errorf("zonal MIG in AI zone %s: err=%v, want 200", aiZone, err)
			continue
		}

		if err := aiOp.Wait(ctx); err != nil {
			t.Errorf("zonal MIG in AI zone %s wait: %v", aiZone, err)
		}
	}

	if _, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: "us-central1-ai9z",
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Name: ptrStr("bad-ai-mig"), InstanceTemplate: ptrStr(link), TargetSize: ptrInt32(1),
		},
	}); err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "us-central1-ai9z") {
		t.Errorf("zonal MIG us-central1-ai9z: err=%v, want 404 naming us-central1-ai9z", err)
	}
}

// TestSDKTemplateDeleteRacesMIGInsert races a template delete against a MIG
// insert naming it: exactly one wins. Either the template goes and the insert
// is a 404, or the MIG lands and the delete is a 400 in use. Run with -race.
func TestSDKTemplateDeleteRacesMIGInsert(t *testing.T) {
	ts := newGCPTestServer(t)
	global, _ := templateClients(t, ts)
	migs := newMIGSDKClient(t, ts)
	ctx := context.Background()

	const rounds = 20

	for i := range rounds {
		name := fmt.Sprintf("race-%d", i)
		mustInsertTemplate(t, ts, name)

		var insertErr, deleteErr error

		var wg sync.WaitGroup

		wg.Go(func() {
			_, insertErr = migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
				Project: testProject, Zone: testZone,
				InstanceGroupManagerResource: &computepb.InstanceGroupManager{
					Name: ptrStr("mig-" + name), TargetSize: ptrInt32(1), InstanceTemplate: ptrStr(name),
				},
			})
		})
		wg.Go(func() {
			_, deleteErr = global.Delete(ctx, &computepb.DeleteInstanceTemplateRequest{Project: testProject, InstanceTemplate: name})
		})
		wg.Wait()

		var gerr *googleapi.Error

		switch {
		case insertErr == nil && deleteErr == nil:
			t.Fatalf("round %d: the template was deleted and a MIG naming it was created", i)
		case insertErr != nil && (!errors.As(insertErr, &gerr) || gerr.Code != 404):
			t.Fatalf("round %d: insert = %v, want 404", i, insertErr)
		case deleteErr != nil && (!errors.As(deleteErr, &gerr) || gerr.Code != 400):
			t.Fatalf("round %d: delete = %v, want 400 in use", i, deleteErr)
		case insertErr != nil && deleteErr != nil:
			t.Fatalf("round %d: both lost: insert %v, delete %v", i, insertErr, deleteErr)
		}
	}
}
