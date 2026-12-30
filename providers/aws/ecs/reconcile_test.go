package ecs

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/ecs/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// running task gets new containers and their handle, a stopped one does not.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.RegisterTaskDefinition(ctx, driver.RegisterTaskDefinitionInput{
		Family: "web", ContainerDefinitions: []driver.ContainerDefinition{{Name: "app", Image: "nginx"}},
	}); err != nil {
		t.Fatal(err)
	}

	tasks, _, err := from.RunTask(ctx, driver.RunTaskInput{TaskDefinition: "web", LaunchType: "EXTERNAL", Count: 2})
	if err != nil || len(tasks) != 2 {
		t.Fatalf("RunTask = %v, %v", tasks, err)
	}

	if _, err := from.StopTask(ctx, "", tasks[1].ARN, "done"); err != nil {
		t.Fatal(err)
	}

	name := trailingID(tasks[0].ARN)
	enginetest.CheckReconcile(t, from, to, again,
		config.ContainerRunSpec{Name: name, Containers: []config.ContainerSpec{{Name: "app", Image: "nginx"}}})

	if got, _ := to.taskHandle(tasks[0].ARN); got != "handle-"+name || to.engineHandles.Len() != 1 {
		t.Errorf("handle = %q of %d, want the new one alone", got, to.engineHandles.Len())
	}
}
