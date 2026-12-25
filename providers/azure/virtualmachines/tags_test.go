package virtualmachines

import (
	"context"
	"fmt"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
		_, err := m.Snapshot(ctx, false)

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
