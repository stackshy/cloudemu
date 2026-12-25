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
