package ecs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	driver "github.com/stackshy/cloudemu/v2/services/ecs/driver"
)

// TestStopTaskDoesNotHoldServiceLock stops a task and launches another while
// the engine still stops the first one's containers: a real engine can take
// seconds, and other tasks must not wait for it.
func TestStopTaskDoesNotHoldServiceLock(t *testing.T) {
	ctx := context.Background()
	rec := &enginetest.Recorder{}
	m := newEngineTestMock(rec.Container())
	task := registerAndRun(t, m, driver.ContainerDefinition{Name: "app", Image: "img"})

	rec.During(t, "container.Stop", func() error {
		_, err := m.StopTask(ctx, "", task.ARN, "bye")

		return err
	}, func() error {
		_, _, err := m.RunTask(ctx, driver.RunTaskInput{TaskDefinition: "web", LaunchType: "EXTERNAL", Count: 1})

		return err
	})

	stopped, _, err := m.DescribeTasks(ctx, "", []string{task.ARN})
	require.NoError(t, err)
	require.Len(t, stopped, 1)
	require.Equal(t, "STOPPED", stopped[0].LastStatus)
	require.Equal(t, 1, rec.Count("container.Stop"))
}
