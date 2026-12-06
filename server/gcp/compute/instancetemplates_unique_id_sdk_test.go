package compute_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"
)

// TestSDKMIGTemplateByUniqueIDAndCanaryInUse proves a template given by its
// unique-id URL (self_link_unique) is accepted on insert and patch, top-level
// and in versions[], is echoed as a name-based self-link, and that a template
// only a canary version references cannot be deleted.
func TestSDKMIGTemplateByUniqueIDAndCanaryInUse(t *testing.T) {
	ts := newGCPTestServer(t)
	global, _ := templateClients(t, ts)
	migs := newMIGSDKClient(t, ts)
	ctx := context.Background()

	primaryLink := mustInsertTemplate(t, ts, "primary")
	canaryLink := mustInsertTemplate(t, ts, "canary")

	uniqueID := func(name string) string {
		got, err := global.Get(ctx, &computepb.GetInstanceTemplateRequest{Project: testProject, InstanceTemplate: name})
		if err != nil {
			t.Fatalf("template Get %s: %v", name, err)
		}

		return strconv.FormatUint(got.GetId(), 10)
	}

	urlOf := func(id string) string {
		return "https://compute.googleapis.com/compute/v1/projects/" + testProject + "/global/instanceTemplates/" + id
	}

	canaryID := uniqueID("canary")
	primaryUnique, canaryUnique := urlOf(uniqueID("primary")), urlOf(canaryID)

	getMIG := func(name string) *computepb.InstanceGroupManager {
		got, err := migs.Get(ctx, &computepb.GetInstanceGroupManagerRequest{Project: testProject, Zone: testZone, InstanceGroupManager: name})
		if err != nil {
			t.Fatalf("MIG Get %s: %v", name, err)
		}

		return got
	}

	if _, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone,
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Name: ptrStr("mig-top"), TargetSize: ptrInt32(1), InstanceTemplate: ptrStr(primaryUnique),
		},
	}); err != nil {
		t.Fatalf("insert with unique-id template: %v", err)
	}

	if got := getMIG("mig-top").GetInstanceTemplate(); got != primaryLink {
		t.Fatalf("unique-id template echo = %q, want %q", got, primaryLink)
	}

	if _, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone,
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Name: ptrStr("mig-canary"), TargetSize: ptrInt32(1),
			Versions: []*computepb.InstanceGroupManagerVersion{
				{InstanceTemplate: ptrStr(primaryUnique), Name: ptrStr("primary")},
				{InstanceTemplate: ptrStr(canaryUnique), Name: ptrStr("canary")},
			},
		},
	}); err != nil {
		t.Fatalf("insert with unique-id versions: %v", err)
	}

	mig := getMIG("mig-canary")
	if len(mig.GetVersions()) != 2 || mig.GetVersions()[0].GetInstanceTemplate() != primaryLink ||
		mig.GetVersions()[1].GetInstanceTemplate() != canaryLink {
		t.Fatalf("versions echo = %v, want %q and %q", mig.GetVersions(), primaryLink, canaryLink)
	}

	// A template only the canary version references is in use, by name or id.
	for _, ref := range []string{"canary", canaryID} {
		_, err := global.Delete(ctx, &computepb.DeleteInstanceTemplateRequest{Project: testProject, InstanceTemplate: ref})

		var gerr *googleapi.Error
		if !errors.As(err, &gerr) || gerr.Code != 400 || len(gerr.Errors) == 0 ||
			gerr.Errors[0].Reason != "resourceInUseByAnotherResource" {
			t.Fatalf("delete canary template %q: want 400 resourceInUseByAnotherResource, got %v", ref, err)
		}
	}

	pop, err := migs.Patch(ctx, &computepb.PatchInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone, InstanceGroupManager: "mig-top",
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{InstanceTemplate: ptrStr(canaryUnique)},
	})
	if err != nil {
		t.Fatalf("patch with unique-id template: %v", err)
	}

	if err := pop.Wait(ctx); err != nil {
		t.Fatalf("patch wait: %v", err)
	}

	if got := getMIG("mig-top").GetInstanceTemplate(); got != canaryLink {
		t.Fatalf("after patch template = %q, want %q", got, canaryLink)
	}

	pop, err = migs.Patch(ctx, &computepb.PatchInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone, InstanceGroupManager: "mig-top",
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Versions: []*computepb.InstanceGroupManagerVersion{{InstanceTemplate: ptrStr(primaryUnique)}},
		},
	})
	if err != nil {
		t.Fatalf("patch versions with unique-id: %v", err)
	}

	if err := pop.Wait(ctx); err != nil {
		t.Fatalf("patch versions wait: %v", err)
	}

	if vs := getMIG("mig-top").GetVersions(); len(vs) != 1 || vs[0].GetInstanceTemplate() != primaryLink {
		t.Fatalf("after versions patch = %v, want %q", vs, primaryLink)
	}

	if _, err := migs.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
		Project: testProject, Zone: testZone,
		InstanceGroupManagerResource: &computepb.InstanceGroupManager{
			Name: ptrStr("mig-bad"), TargetSize: ptrInt32(1), InstanceTemplate: ptrStr(urlOf("999")),
		},
	}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("unknown unique id: want 404, got %v", err)
	}
}
