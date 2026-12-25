package compute_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
	"google.golang.org/api/googleapi"
)

// TestSDKMIGPatchRaces patches a group while it is deleted, and while it is
// resized. A deleted group stays gone and a resize is never undone.
func TestSDKMIGPatchRaces(t *testing.T) {
	const rounds = 300

	ts := newGCPTestServer(t)
	client := newMIGSDKClient(t, ts)
	template := mustInsertTemplate(t, ts, "tmpl")
	ctx := context.Background()

	insert := func(name string) {
		if _, err := client.Insert(ctx, &computepb.InsertInstanceGroupManagerRequest{
			Project: testProject, Zone: testZone,
			InstanceGroupManagerResource: &computepb.InstanceGroupManager{
				Name: ptrStr(name), TargetSize: ptrInt32(1), InstanceTemplate: ptrStr(template),
			},
		}); err != nil {
			t.Fatal(err)
		}
	}
	patch := func(name string) error {
		_, err := client.Patch(ctx, &computepb.PatchInstanceGroupManagerRequest{
			Project: testProject, Zone: testZone, InstanceGroupManager: name,
			InstanceGroupManagerResource: &computepb.InstanceGroupManager{BaseInstanceName: ptrStr("vm")},
		})

		return err
	}
	get := func(name string) (*computepb.InstanceGroupManager, error) {
		return client.Get(ctx, &computepb.GetInstanceGroupManagerRequest{Project: testProject, Zone: testZone, InstanceGroupManager: name})
	}

	var back, undone int

	for i := range rounds {
		gone, sized := fmt.Sprintf("gone-%d", i), fmt.Sprintf("sized-%d", i)
		insert(gone)
		insert(sized)

		var (
			wg                 sync.WaitGroup
			deleted, late      error
			resized, sizePatch error
		)

		wg.Go(func() { late = patch(gone) })
		wg.Go(func() {
			_, deleted = client.Delete(ctx, &computepb.DeleteInstanceGroupManagerRequest{
				Project: testProject, Zone: testZone, InstanceGroupManager: gone,
			})
		})
		wg.Wait()

		wg.Go(func() { sizePatch = patch(sized) })
		wg.Go(func() {
			_, resized = client.Resize(ctx, &computepb.ResizeInstanceGroupManagerRequest{
				Project: testProject, Zone: testZone, InstanceGroupManager: sized, Size: 5,
			})
		})
		wg.Wait()

		if err := errors.Join(deleted, resized, sizePatch); err != nil {
			t.Fatal(err)
		}

		var gerr *googleapi.Error
		if late != nil && (!errors.As(late, &gerr) || gerr.Code != 404) {
			t.Fatalf("patch of a group being deleted: %v, want success or 404", late)
		}

		if _, err := get(gone); err == nil {
			back++
		}

		if g, err := get(sized); err != nil || g.GetTargetSize() != 5 || g.GetBaseInstanceName() != "vm" {
			undone++
		}
	}

	if back != 0 || undone != 0 {
		t.Fatalf("of %d rounds, %d deleted groups are back and %d resizes or patches are lost, want none", rounds, back, undone)
	}
}
