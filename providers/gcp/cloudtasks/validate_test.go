package cloudtasks_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/providers/gcp/cloudtasks"
	"github.com/stackshy/cloudemu/v2/services/cloudtasks/driver"
)

func TestRefusals(t *testing.T) {
	const parent = "projects/demo/locations/us-central1"

	m := cloudtasks.New(config.NewOptions())
	create := func(name string) func() error {
		return func() error {
			_, err := m.CreateQueue(t.Context(), driver.QueueConfig{Name: name, Parent: parent})

			return err
		}
	}

	drivertest.RunRefusals(t, []drivertest.Refusal{
		{Name: "no name", Call: create(""), Reason: "invalidArgument", Message: "queue name is required"},
		{Name: "no id in the name", Call: create(parent + "/queues/"), Reason: "invalidArgument", Message: "queue name is required"},
		{
			Name: "another parent", Call: create("projects/demo/locations/global/queues/q1"),
			Message: "Queue name projects/demo/locations/global/queues/q1 must be under the parent " + parent,
		},
	})
}

// TestCreateQueueUnderParent gives the queue its full name, whether the client
// sends the id or the full name.
func TestCreateQueueUnderParent(t *testing.T) {
	const parent = "projects/demo/locations/us-central1"

	for _, name := range []string{"q1", parent + "/queues/q1"} {
		q, err := cloudtasks.New(config.NewOptions()).CreateQueue(t.Context(), driver.QueueConfig{Name: name, Parent: parent})
		if err != nil || q.Name != parent+"/queues/q1" {
			t.Errorf("%s: queue = %+v, err = %v", name, q, err)
		}
	}
}
