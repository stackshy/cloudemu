package seed_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/seed"
)

func TestSeedGCPProjects(t *testing.T) {
	f, err := seed.Load([]byte(`{"gcpProjects":["seeded-one","seeded-two"]}`))
	if err != nil {
		t.Fatal(err)
	}

	if f.ResourceCount() != 2 {
		t.Errorf("ResourceCount = %d, want 2", f.ResourceCount())
	}

	cloud := cloudemu.NewGCP()
	target := seed.Target{Projects: cloud.ResourceManager.Mock}

	if err := seed.Apply(t.Context(), f, target); err != nil {
		t.Fatal(err)
	}

	for _, id := range f.GCPProjects {
		if _, err := cloud.ResourceManager.GetProject(t.Context(), id); err != nil {
			t.Errorf("GetProject(%s): %v", id, err)
		}
	}

	if err := seed.Apply(t.Context(), f, target); err == nil {
		t.Error("seeding an existing project succeeded")
	}

	if err := seed.Apply(t.Context(), f, target, seed.IgnoreExisting()); err != nil {
		t.Errorf("with IgnoreExisting: %v", err)
	}

	if err := seed.Apply(t.Context(), f, seed.Target{}); err == nil {
		t.Error("a target without a project store accepted the fixture")
	}

	if err := seed.Apply(t.Context(), seed.Fixtures{GCPProjects: []string{""}}, target); err == nil {
		t.Error("an empty id was accepted")
	}
}
