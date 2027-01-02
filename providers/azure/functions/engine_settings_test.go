package functions

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// settingsEngine is a fakeEngine that records the settings of the last
// invocation.
type settingsEngine struct {
	*fakeEngine
	got config.FunctionSettings
}

func (e *settingsEngine) Invoke(ctx context.Context, name string, event []byte) (config.FunctionResult, error) {
	e.got, _ = config.FunctionSettingsFrom(ctx)

	return e.fakeEngine.Invoke(ctx, name, event)
}

func TestConfigurationUpdateReachesEngine(t *testing.T) {
	ctx := context.Background()
	eng := &settingsEngine{fakeEngine: newFakeEngine()}
	m := newEngineMock(eng)

	cfg := engineFuncConfig()
	cfg.Environment = map[string]string{"STAGE": "one"}

	if _, err := m.CreateFunction(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	assertInvokedWith := func(want config.FunctionSettings) {
		t.Helper()

		if _, err := m.Invoke(ctx, driver.InvokeInput{FunctionName: "real-fn"}); err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(eng.got, want) {
			t.Errorf("invoked with %+v, want %+v", eng.got, want)
		}
	}

	assertInvokedWith(config.FunctionSettings{
		Runtime: "python|3.12", Handler: "function_app.main", Env: map[string]string{"STAGE": "one"},
	})

	_, err := m.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{
		Environment: map[string]string{"STAGE": "two"}, Handler: "main.two", Runtime: "python|3.11", Timeout: 9,
	})
	if err != nil {
		t.Fatal(err)
	}

	assertInvokedWith(config.FunctionSettings{
		Runtime: "python|3.11", Handler: "main.two", Env: map[string]string{"STAGE": "two"}, Timeout: 9,
	})
}
