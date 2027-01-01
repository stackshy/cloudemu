package compute

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func TestDescribeIsScopedToProject(t *testing.T) {
	m := newTestMock()
	bg := context.Background()
	pb := scope.WithProject(bg, "p-b")

	if _, err := m.RunInstances(bg, driver.InstanceConfig{ImageID: "img"}, 1); err != nil {
		t.Fatal(err)
	}

	if _, err := m.RunInstances(pb, driver.InstanceConfig{ImageID: "img"}, 1); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateVolume(pb, driver.VolumeConfig{Size: 10}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		ctx       context.Context
		wantInst  int
		wantVols  int
		wantOwner string
	}{
		{"unstamped is the default project", bg, 1, 0, "test-project"},
		{"stamped project", pb, 1, 1, "p-b"},
		{"other project", scope.WithProject(bg, "p-c"), 0, 0, ""},
		{"all projects", scope.AllProjects(bg), 2, 1, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			insts, _ := m.DescribeInstances(tc.ctx, nil, nil)
			vols, _ := m.DescribeVolumes(tc.ctx, nil)

			if len(insts) != tc.wantInst || len(vols) != tc.wantVols {
				t.Fatalf("instances=%d volumes=%d, want %d/%d", len(insts), len(vols), tc.wantInst, tc.wantVols)
			}

			if tc.wantOwner != "" && insts[0].Tags[ProjectTag] != tc.wantOwner {
				t.Errorf("owner tag = %q, want %q", insts[0].Tags[ProjectTag], tc.wantOwner)
			}
		})
	}
}

func TestMIGAndTemplateSameNameTwoProjects(t *testing.T) {
	m := newTestMock()

	for _, p := range []string{"", "p-b"} {
		if err := m.CreateInstanceTemplateGCP(t.Context(), driver.GCPInstanceTemplate{Project: p, Name: "it"}); err != nil {
			t.Fatalf("template in %q: %v", p, err)
		}

		if err := m.CreateInstanceGroupManagerGCP(t.Context(), driver.GCPInstanceGroupManager{
			Project: p, Name: "mig", Zone: testZone, TargetSize: 1, InstanceTemplate: "it",
		}); err != nil {
			t.Fatalf("mig in %q: %v", p, err)
		}
	}

	if err := m.ResizeInstanceGroupManagerGCP(t.Context(), "p-b", testZone, "mig", 4); err != nil {
		t.Fatal(err)
	}

	if a, err := m.GetInstanceGroupManagerGCP(t.Context(), "", testZone, "mig"); err != nil || a.TargetSize != 1 {
		t.Errorf("default-project mig = %+v, %v after resizing p-b's, want size 1", a, err)
	}

	if list, err := m.ListInstanceGroupManagersGCP(t.Context(), "p-c", testZone); err != nil || len(list) != 0 {
		t.Errorf("p-c lists %v, %v, want no migs", list, err)
	}

	if err := m.DeleteInstanceGroupManagerGCP(t.Context(), "p-b", testZone, "mig"); err != nil {
		t.Fatal(err)
	}

	if err := m.DeleteInstanceTemplateGCP(t.Context(), "p-b", "", "it"); err != nil {
		t.Errorf("deleting p-b's template blocked by the default project's mig: %v", err)
	}

	if _, err := m.GetInstanceTemplateGCP(t.Context(), "", "", "it"); err != nil {
		t.Error("default-project template gone after deleting p-b's")
	}
}

func TestRestoreKeepsProject(t *testing.T) {
	bg := context.Background()
	pb := scope.WithProject(bg, "p-b")
	src := newTestMock()

	if _, err := src.RunInstances(bg, driver.InstanceConfig{ImageID: "img"}, 1); err != nil {
		t.Fatal(err)
	}

	if _, err := src.CreateVolume(pb, driver.VolumeConfig{Size: 10}); err != nil {
		t.Fatal(err)
	}

	seg, err := snapshottest.Take(bg, src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestMock()
	if err := dst.Restore(bg, seg); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]struct {
		ctx         context.Context
		insts, vols int
	}{"default project": {bg, 1, 0}, "p-b": {pb, 0, 1}} {
		insts, _ := dst.DescribeInstances(want.ctx, nil, nil)
		vols, _ := dst.DescribeVolumes(want.ctx, nil)

		if len(insts) != want.insts || len(vols) != want.vols {
			t.Errorf("%s: %d instances and %d volumes, want %d and %d", name, len(insts), len(vols), want.insts, want.vols)
		}
	}
}
