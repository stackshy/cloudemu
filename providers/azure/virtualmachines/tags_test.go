package virtualmachines

import (
	"context"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// stoppedVM launches one VM with a tag and stops it.
func stoppedVM(t *testing.T, ctx context.Context, m *Mock, tags map[string]string) string {
	t.Helper()

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img", InstanceType: "Standard_B1s", Tags: tags}, 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	if err := m.StopInstances(ctx, []string{insts[0].ID}); err != nil {
		t.Fatalf("StopInstances: %v", err)
	}

	return insts[0].ID
}

// TestConcurrentTags runs ModifyInstance and PatchInstance tag writes next to
// DescribeInstances and Snapshot from 8 goroutines. Before the store handed
// writers a clone, the tag map of the stored VM was written in place while
// readers ranged over it: "concurrent map writes" or a -race report.
func TestConcurrentTags(t *testing.T) {
	const workers, rounds = 8, 200

	ctx := context.Background()
	m := newTestMock()
	id := stoppedVM(t, ctx, m, map[string]string{"app": "web"})

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				if err := concurrentTagStep(ctx, m, id, w, i); err != nil {
					t.Error(err)

					return
				}
			}
		}()
	}

	wg.Wait()

	got, err := m.DescribeInstances(ctx, []string{id}, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("DescribeInstances: %v, %d results", err, len(got))
	}
}

func concurrentTagStep(ctx context.Context, m *Mock, id string, w, i int) error {
	tag := map[string]string{fmt.Sprintf("k%d", i%8): fmt.Sprint(w)}

	switch (w + i) % 4 {
	case 0:
		return m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{Tags: tag})
	case 1:
		return m.PatchInstance(ctx, id, driver.AzureVMPatch{Tags: tag})
	case 2:
		got, err := m.DescribeInstances(ctx, nil, nil)
		for _, inst := range got {
			for k, v := range inst.Tags {
				_ = k + v
			}
		}

		return err
	default:
		_, err := snapshottest.Take(ctx, m, snapshot.Options{})

		return err
	}
}

// TestModifyInstanceTags covers the edit itself: tags merge into a clone, a
// running VM is refused with its tags unchanged, an untagged VM can be
// tagged, and a describe result taken before the edit does not change.
func TestModifyInstanceTags(t *testing.T) {
	ctx := context.Background()

	t.Run("merge", func(t *testing.T) {
		m := newTestMock()
		id := stoppedVM(t, ctx, m, map[string]string{"app": "web"})

		before, _ := m.DescribeInstances(ctx, []string{id}, nil)

		if err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{Tags: map[string]string{"env": "prod"}}); err != nil {
			t.Fatalf("ModifyInstance: %v", err)
		}

		after, _ := m.DescribeInstances(ctx, []string{id}, nil)
		if after[0].Tags["app"] != "web" || after[0].Tags["env"] != "prod" {
			t.Fatalf("tags after = %v, want app=web env=prod", after[0].Tags)
		}

		if _, ok := before[0].Tags["env"]; ok {
			t.Fatalf("describe result taken before the edit changed: %v", before[0].Tags)
		}
	})

	t.Run("running refused", func(t *testing.T) {
		m := newTestMock()

		insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img", Tags: map[string]string{"app": "web"}}, 1)
		if err != nil {
			t.Fatal(err)
		}

		err = m.ModifyInstance(ctx, insts[0].ID, driver.ModifyInstanceInput{Tags: map[string]string{"env": "prod"}})
		if !cerrors.IsFailedPrecondition(err) {
			t.Fatalf("ModifyInstance on a running VM: %v, want FailedPrecondition", err)
		}

		got, _ := m.DescribeInstances(ctx, []string{insts[0].ID}, nil)
		if _, ok := got[0].Tags["env"]; ok {
			t.Fatalf("refused edit was stored: %v", got[0].Tags)
		}
	})

	t.Run("untagged", func(t *testing.T) {
		m := newTestMock()
		id := stoppedVM(t, ctx, m, nil)

		if err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{Tags: map[string]string{"env": "prod"}}); err != nil {
			t.Fatalf("ModifyInstance: %v", err)
		}

		got, _ := m.DescribeInstances(ctx, []string{id}, nil)
		if got[0].Tags["env"] != "prod" {
			t.Fatalf("tags = %v, want env=prod", got[0].Tags)
		}
	})

	t.Run("missing", func(t *testing.T) {
		err := newTestMock().ModifyInstance(ctx, "nope", driver.ModifyInstanceInput{Tags: map[string]string{"a": "b"}})
		if !cerrors.IsNotFound(err) {
			t.Fatalf("ModifyInstance on a missing VM: %v, want NotFound", err)
		}
	})
}

// both runs a and b at the same time and returns their errors.
func both(a, b func() error) (errA, errB error) {
	var wg sync.WaitGroup

	wg.Add(2)

	go func() { defer wg.Done(); errA = a() }()
	go func() { defer wg.Done(); errB = b() }()

	wg.Wait()

	return errA, errB
}

// describeOne returns the one VM with id.
func describeOne(t *testing.T, ctx context.Context, m *Mock, id string) driver.Instance {
	t.Helper()

	got, err := m.DescribeInstances(ctx, []string{id}, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("DescribeInstances(%s): %v, %d results", id, err, len(got))
	}

	return got[0]
}

// patchTag returns a PatchInstance call that sets tag r=v.
func patchTag(ctx context.Context, m *Mock, id, v string) func() error {
	return func() error { return m.PatchInstance(ctx, id, driver.AzureVMPatch{Tags: map[string]string{"r": v}}) }
}

// TestLifecycleNextToTagPatch runs every VM writer next to a PatchInstance
// tag edit. PatchInstance stores a clone, so a writer that changed the
// stored VM outside the store lock lost its change whenever the clone was
// taken first: the VM read stopped while the state machine said running, and
// every later Start failed.
func TestLifecycleNextToTagPatch(t *testing.T) {
	const rounds = 400

	ctx := context.Background()

	t.Run("start and stop", func(t *testing.T) {
		m := newTestMock()
		id := stoppedVM(t, ctx, m, nil)

		for i := range rounds {
			v := fmt.Sprint(i)

			steps := []struct {
				name string
				do   func([]string) error
				want string
			}{
				{"start", func(ids []string) error { return m.StartInstances(ctx, ids) }, "running"},
				{"stop", func(ids []string) error { return m.StopInstances(ctx, ids) }, "stopped"},
			}

			for _, s := range steps {
				errA, errB := both(func() error { return s.do([]string{id}) }, patchTag(ctx, m, id, v))
				if errA != nil || errB != nil {
					t.Fatalf("round %d: %s: %v, patch: %v", i, s.name, errA, errB)
				}

				if got := describeOne(t, ctx, m, id); got.State != s.want || got.Tags["r"] != v {
					t.Fatalf("round %d: after a concurrent %s and patch: state %q tags %v, want %q r=%s",
						i, s.name, got.State, got.Tags, s.want, v)
				}

				if err := s.do([]string{id}); err != nil {
					t.Fatalf("round %d: a second %s: %v", i, s.name, err)
				}
			}
		}
	})

	t.Run("generalize and vpc", func(t *testing.T) {
		for i := range rounds {
			m := newTestMock()
			id := stoppedVM(t, ctx, m, nil)
			v := fmt.Sprint(i)

			if _, err := both(func() error { return m.GeneralizeInstance(ctx, id) }, patchTag(ctx, m, id, v)); err != nil {
				t.Fatalf("round %d: GeneralizeInstance: %v", i, err)
			}

			if _, err := both(func() error { return m.SetInstanceVPC(id, "vnet-"+v) }, patchTag(ctx, m, id, v)); err != nil {
				t.Fatalf("round %d: SetInstanceVPC: %v", i, err)
			}

			if got := describeOne(t, ctx, m, id); !got.Generalized || got.VPCID != "vnet-"+v || got.Tags["r"] != v {
				t.Fatalf("round %d: generalized %v vpc %q tags %v, want true vnet-%s r=%s", i, got.Generalized, got.VPCID, got.Tags, v, v)
			}
		}
	})

	t.Run("terminate engine backed", func(t *testing.T) {
		for i := range rounds {
			m, _ := newVMMockWithVNet(&failOnNthProvision{})
			insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img", InstanceType: "Standard_B1s"}, 1)
			if err != nil {
				t.Fatal(err)
			}

			id, v := insts[0].ID, fmt.Sprint(i)

			errA, errB := both(func() error { return m.TerminateInstances(ctx, []string{id}) }, patchTag(ctx, m, id, v))
			if errA != nil || errB != nil {
				t.Fatalf("round %d: terminate: %v, patch: %v", i, errA, errB)
			}

			if got := describeOne(t, ctx, m, id); got.State != "terminated" || got.Tags["r"] != v {
				t.Fatalf("round %d: after a concurrent terminate and patch: state %q tags %v, want terminated r=%s",
					i, got.State, got.Tags, v)
			}
		}
	})
}
