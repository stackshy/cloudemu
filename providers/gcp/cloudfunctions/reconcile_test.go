package cloudfunctions

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/enginetest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestReconcileProvisionsEngineBackedResources: a restored
// function that ran in the engine is deployed again with its latest code, one
// without code is not.
func TestReconcileProvisionsEngineBackedResources(t *testing.T) {
	ctx := t.Context()

	made, again := &enginetest.Recorder{}, &enginetest.Recorder{Host: "127.0.0.2"}
	from, to := New(config.NewOptions(made.Options()...)), New(config.NewOptions(again.Options()...))

	if _, err := from.CreateFunction(ctx, driver.FunctionConfig{
		Name: "run", Runtime: "python312", Handler: "main.handler", Code: []byte("v1"), Framework: "http",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.UpdateFunction(ctx, "run", driver.FunctionConfig{Code: []byte("v2"), Framework: "http"}); err != nil {
		t.Fatal(err)
	}

	if _, err := from.CreateFunction(ctx, driver.FunctionConfig{
		Name: "stub", Runtime: "python312", Handler: "main.handler",
	}); err != nil {
		t.Fatal(err)
	}

	enginetest.CheckReconcile(t, from, to, again, made.Requests()[1])

	if n := again.Count("function.Deploy"); n != 1 {
		t.Errorf("%d deploys, want 1", n)
	}

	if _, err := to.Invoke(ctx, driver.InvokeInput{FunctionName: "run"}); err != nil || again.Count("function.Invoke") != 1 {
		t.Errorf("Invoke = %v with calls %v, want one engine invoke", err, again.Calls())
	}
}
