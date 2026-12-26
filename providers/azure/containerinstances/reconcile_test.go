package containerinstances

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/containerinstances/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// group with restart policy Always runs again. One that ran to completion does
// not.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	for name, policy := range map[string]string{"web": restartPolicyAlways, "job": "Never"} {
		if _, err := from.CreateContainerGroup(ctx, driver.ContainerGroupConfig{
			Name: name, RestartPolicy: policy, Containers: []driver.ContainerConfig{{Name: "c", Image: "busybox"}},
		}); err != nil {
			t.Fatal(err)
		}
	}

	enginetest.CheckReconcile(t, from, to, again,
		config.ContainerRunSpec{Name: "web", Containers: []config.ContainerSpec{{Name: "c", Image: "busybox"}}})

	web, _ := to.groups.Get(groupKey("", "", "web"))
	job, _ := to.groups.Get(groupKey("", "", "job"))

	if web.handle != "handle-web" || !web.engineBacked || job.handle != "" || job.engineBacked {
		t.Errorf("web = %+v, job = %+v, want only web on the engine", web, job)
	}
}
