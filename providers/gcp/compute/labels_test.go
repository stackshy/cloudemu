package compute

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// stoppedInstance launches one instance with a label and stops it.
func stoppedInstance(t *testing.T, ctx context.Context, m *Mock, labels map[string]string) string {
	t.Helper()

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-small", Tags: labels}, 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}

	if err := m.StopInstances(ctx, []string{insts[0].ID}); err != nil {
		t.Fatalf("StopInstances: %v", err)
	}

	return insts[0].ID
}

// TestConcurrentLabels runs ModifyInstance and MutateInstanceGCP label
// writes next to DescribeInstances and Snapshot from 8 goroutines. Before
// ModifyInstance wrote through a clone, it changed the stored label map in
// place while readers ranged over it: "concurrent map writes" or a -race
// report.
func TestConcurrentLabels(t *testing.T) {
	const workers, rounds = 8, 200

	ctx := context.Background()
	m := newTestMock()
	id := stoppedInstance(t, ctx, m, map[string]string{"app": "web"})

	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				if err := concurrentLabelStep(ctx, m, id, w, i); err != nil {
					t.Error(err)

					return
				}
			}
		}()
	}

	wg.Wait()
}

func concurrentLabelStep(ctx context.Context, m *Mock, id string, w, i int) error {
	label := map[string]string{fmt.Sprintf("k%d", i%8): fmt.Sprint(w)}

	switch (w + i) % 4 {
	case 0:
		return m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{Tags: label})
	case 1:
		return m.MutateInstanceGCP(ctx, id, label, nil, "")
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

// TestModifyInstanceLabels covers the edit itself: labels merge into a
// clone, a running instance is refused with its labels unchanged, an
// unlabelled instance can be labelled, and a describe result taken before
// the edit does not change.
func TestModifyInstanceLabels(t *testing.T) {
	ctx := context.Background()

	t.Run("merge", func(t *testing.T) {
		m := newTestMock()
		id := stoppedInstance(t, ctx, m, map[string]string{"app": "web"})

		before, _ := m.DescribeInstances(ctx, []string{id}, nil)

		if err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{Tags: map[string]string{"env": "prod"}}); err != nil {
			t.Fatalf("ModifyInstance: %v", err)
		}

		after, _ := m.DescribeInstances(ctx, []string{id}, nil)
		if after[0].Tags["app"] != "web" || after[0].Tags["env"] != "prod" {
			t.Fatalf("labels after = %v, want app=web env=prod", after[0].Tags)
		}

		if _, ok := before[0].Tags["env"]; ok {
			t.Fatalf("describe result taken before the edit changed: %v", before[0].Tags)
		}
	})

	t.Run("running refused", func(t *testing.T) {
		m := newTestMock()

		insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "debian-12", Tags: map[string]string{"app": "web"}}, 1)
		if err != nil {
			t.Fatal(err)
		}

		err = m.ModifyInstance(ctx, insts[0].ID, driver.ModifyInstanceInput{Tags: map[string]string{"env": "prod"}})
		if !cerrors.IsFailedPrecondition(err) {
			t.Fatalf("ModifyInstance on a running instance: %v, want FailedPrecondition", err)
		}

		got, _ := m.DescribeInstances(ctx, []string{insts[0].ID}, nil)
		if _, ok := got[0].Tags["env"]; ok {
			t.Fatalf("refused edit was stored: %v", got[0].Tags)
		}
	})

	t.Run("unlabelled", func(t *testing.T) {
		m := newTestMock()
		id := stoppedInstance(t, ctx, m, nil)

		if err := m.ModifyInstance(ctx, id, driver.ModifyInstanceInput{Tags: map[string]string{"env": "prod"}}); err != nil {
			t.Fatalf("ModifyInstance: %v", err)
		}

		got, _ := m.DescribeInstances(ctx, []string{id}, nil)
		if got[0].Tags["env"] != "prod" {
			t.Fatalf("labels = %v, want env=prod", got[0].Tags)
		}
	})

	t.Run("missing", func(t *testing.T) {
		err := newTestMock().ModifyInstance(ctx, "nope", driver.ModifyInstanceInput{Tags: map[string]string{"a": "b"}})
		if !cerrors.IsNotFound(err) {
			t.Fatalf("ModifyInstance on a missing instance: %v, want NotFound", err)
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

// describeOne returns the one instance with id.
func describeOne(t *testing.T, ctx context.Context, m *Mock, id string) driver.Instance {
	t.Helper()

	got, err := m.DescribeInstances(ctx, []string{id}, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("DescribeInstances(%s): %v, %d results", id, err, len(got))
	}

	return got[0]
}

// setLabel returns a MutateInstanceGCP call (the setLabels path) that sets
// label r=v.
func setLabel(ctx context.Context, m *Mock, id, v string) func() error {
	return func() error { return m.MutateInstanceGCP(ctx, id, map[string]string{"r": v}, nil, "") }
}

// okEngine is a compute engine that always provisions, so instances are
// engine backed and Terminate deprovisions them.
type okEngine struct{}

func (okEngine) Provision(context.Context, config.ComputeProvisionRequest) (config.ComputeProvisionResult, error) {
	return config.ComputeProvisionResult{IP: "10.0.0.5"}, nil
}

func (okEngine) ConsoleOutput(context.Context, string) ([]byte, error) { return nil, nil }
func (okEngine) Deprovision(context.Context, string) error             { return nil }

// TestLifecycleNextToSetLabels runs every instance writer next to a
// setLabels edit. MutateInstanceGCP stores a clone, so a writer that changed
// the stored instance outside the store lock lost its change whenever the
// clone was taken first: the instance read stopped while the state machine
// said running, and a second Start failed.
func TestLifecycleNextToSetLabels(t *testing.T) {
	const rounds = 400

	ctx := context.Background()

	t.Run("start and stop", func(t *testing.T) {
		m := newTestMock()
		id := stoppedInstance(t, ctx, m, nil)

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
				errA, errB := both(func() error { return s.do([]string{id}) }, setLabel(ctx, m, id, v))
				if errA != nil || errB != nil {
					t.Fatalf("round %d: %s: %v, setLabels: %v", i, s.name, errA, errB)
				}

				if got := describeOne(t, ctx, m, id); got.State != s.want || got.Tags["r"] != v {
					t.Fatalf("round %d: after a concurrent %s and setLabels: state %q labels %v, want %q r=%s",
						i, s.name, got.State, got.Tags, s.want, v)
				}

				if err := s.do([]string{id}); err != nil {
					t.Fatalf("round %d: a second %s: %v", i, s.name, err)
				}
			}
		}
	})

	t.Run("network tags", func(t *testing.T) {
		m := newTestMock()
		id := stoppedInstance(t, ctx, m, nil)

		for i := range rounds {
			v := fmt.Sprint(i)

			setTags := func() error {
				return m.UpdateInstanceGCP(ctx, id, &driver.GCPInstanceUpdate{NetworkTags: &[]string{"net-" + v}})
			}

			if _, err := both(setTags, setLabel(ctx, m, id, v)); err != nil {
				t.Fatalf("round %d: network tags: %v", i, err)
			}

			if got := describeOne(t, ctx, m, id); !slices.Equal(got.NetworkTags, []string{"net-" + v}) || got.Tags["r"] != v {
				t.Fatalf("round %d: network tags %v labels %v, want net-%s r=%s", i, got.NetworkTags, got.Tags, v, v)
			}
		}
	})

	t.Run("terminate engine backed", func(t *testing.T) {
		clk := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))

		for i := range rounds {
			m := New(config.NewOptions(config.WithClock(clk), config.WithRegion("us-central1"),
				config.WithProjectID("test-project"), config.WithComputeEngine(okEngine{})))

			insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "debian-12", InstanceType: "e2-small"}, 1)
			if err != nil {
				t.Fatal(err)
			}

			id, v := insts[0].ID, fmt.Sprint(i)

			errA, errB := both(func() error { return m.TerminateInstances(ctx, []string{id}) }, setLabel(ctx, m, id, v))
			if errA != nil || errB != nil {
				t.Fatalf("round %d: terminate: %v, setLabels: %v", i, errA, errB)
			}

			if got := describeOne(t, ctx, m, id); got.State != "terminated" || got.Tags["r"] != v {
				t.Fatalf("round %d: after a concurrent terminate and setLabels: state %q labels %v, want terminated r=%s",
					i, got.State, got.Tags, v)
			}
		}
	})
}
