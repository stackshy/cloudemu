package compute_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	gcpcompute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
)

// TestConcurrentLabelsSDK sends compute SetLabels from 4 goroutines while 4
// others Get the same instance through the real cloud.google.com/go client.
// The serve label path writes a clone under the store lock; under -race a
// write to the instance a Get is reading is reported.
func TestConcurrentLabelsSDK(t *testing.T) {
	const writers, readers, rounds = 4, 4, 15

	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name:        ptrStr("labels-vm"),
		MachineType: ptrStr("zones/" + testZone + "/machineTypes/n1-standard-1"),
		Labels:      map[string]string{"env": "prod"},
	})

	var wg sync.WaitGroup

	for w := range writers + readers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range rounds {
				var err error
				if w < writers {
					err = setLabels(ctx, client, map[string]string{"writer": fmt.Sprint(w), "round": fmt.Sprint(i)})
				} else {
					_, err = client.Get(ctx, &computepb.GetInstanceRequest{Project: testProject, Zone: testZone, Instance: "labels-vm"})
				}

				if err != nil {
					t.Error(err)

					return
				}
			}
		}()
	}

	wg.Wait()

	got := mustGet(t, client, testZone, "labels-vm").GetLabels()
	if got["round"] != fmt.Sprint(rounds-1) || got["writer"] == "" {
		t.Errorf("labels after the SetLabels calls = %v, want one writer's last round", got)
	}
}

func setLabels(ctx context.Context, client *gcpcompute.InstancesClient, labels map[string]string) error {
	op, err := client.SetLabels(ctx, &computepb.SetLabelsInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "labels-vm",
		InstancesSetLabelsRequestResource: &computepb.InstancesSetLabelsRequest{Labels: labels},
	})
	if err != nil {
		return fmt.Errorf("SetLabels: %w", err)
	}

	if err := op.Wait(ctx); err != nil {
		return fmt.Errorf("SetLabels wait: %w", err)
	}

	return nil
}

// TestPowerNextToSetLabelsSDK sends compute Stop and Start each next to a
// SetLabels through the real cloud.google.com/go client, then reads the
// instance. SetLabels stores a clone of the instance; a power action that
// wrote the stored instance outside the store lock was lost whenever the
// clone was taken first, so the instance read TERMINATED after a successful
// start and the next start was refused.
func TestPowerNextToSetLabelsSDK(t *testing.T) {
	const rounds = 200

	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name:        ptrStr("labels-vm"),
		MachineType: ptrStr("zones/" + testZone + "/machineTypes/n1-standard-1"),
	})

	steps := []struct {
		name string
		do   func() error
		want string
	}{
		{"stop", func() error {
			return waitOp(client.Stop(ctx, &computepb.StopInstanceRequest{Project: testProject, Zone: testZone, Instance: "labels-vm"}))
		}, "TERMINATED"},
		{"start", func() error {
			return waitOp(client.Start(ctx, &computepb.StartInstanceRequest{Project: testProject, Zone: testZone, Instance: "labels-vm"}))
		}, "RUNNING"},
	}

	for i := range rounds {
		for _, s := range steps {
			v := fmt.Sprint(i)

			var actErr, labelErr error

			var wg sync.WaitGroup

			wg.Add(2)

			go func() { defer wg.Done(); actErr = s.do() }()
			go func() { defer wg.Done(); labelErr = setLabels(ctx, client, map[string]string{"round": v}) }()

			wg.Wait()

			if actErr != nil || labelErr != nil {
				t.Fatalf("round %d: %s: %v, SetLabels: %v", i, s.name, actErr, labelErr)
			}

			got := mustGet(t, client, testZone, "labels-vm")
			if got.GetStatus() != s.want || got.GetLabels()["round"] != v {
				t.Fatalf("round %d: after a concurrent %s and SetLabels: status %q labels %v, want %s round=%s",
					i, s.name, got.GetStatus(), got.GetLabels(), s.want, v)
			}

			if err := s.do(); err != nil {
				t.Fatalf("round %d: a second %s: %v", i, s.name, err)
			}
		}
	}
}

// waitOp waits for the operation a compute call returned.
func waitOp(op *gcpcompute.Operation, err error) error {
	if err != nil {
		return err
	}

	return op.Wait(context.Background())
}
