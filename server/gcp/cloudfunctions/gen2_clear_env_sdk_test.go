package cloudfunctions_test

import (
	"context"
	"testing"

	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"

	"github.com/stackshy/cloudemu/v2"
)

// TestSDKGen2PatchClearsEnvironment checks what the function itself runs with:
// a patch that names environmentVariables and sends none clears them, and a
// patch of another field keeps them.
func TestSDKGen2PatchClearsEnvironment(t *testing.T) {
	cloud := cloudemu.NewGCP()
	fns, _, _ := serveFunctionsAndRun(t, cloud)
	ctx := context.Background()
	name := runParent + "/functions/envs"

	environment := func() map[string]string {
		info, err := cloud.CloudFunctions.GetFunction(ctx, "envs")
		if err != nil {
			t.Fatalf("GetFunction: %v", err)
		}

		return info.Environment
	}

	patch := func(mask string, sc *cloudfunctions2.ServiceConfig) {
		if _, err := fns.Projects.Locations.Functions.Patch(name, &cloudfunctions2.Function{ServiceConfig: sc}).
			UpdateMask(mask).Context(ctx).Do(); err != nil {
			t.Fatalf("Patch %s: %v", mask, err)
		}
	}

	body := gen2Body()
	body.ServiceConfig = &cloudfunctions2.ServiceConfig{EnvironmentVariables: map[string]string{"FOO": "bar"}}

	if _, err := fns.Projects.Locations.Functions.Create(runParent, body).FunctionId("envs").Context(ctx).Do(); err != nil {
		t.Fatalf("Create: %v", err)
	}

	patch("serviceConfig.availableMemory", &cloudfunctions2.ServiceConfig{AvailableMemory: "512M"})

	if env := environment(); env["FOO"] != "bar" {
		t.Fatalf("environment after a memory patch = %v, want FOO=bar", env)
	}

	// The settings can be sent empty, or the whole block left out.
	for _, sc := range []*cloudfunctions2.ServiceConfig{{}, nil} {
		patch("serviceConfig.environmentVariables", body.ServiceConfig)

		if env := environment(); env["FOO"] != "bar" {
			t.Fatalf("environment after setting it = %v, want FOO=bar", env)
		}

		patch("serviceConfig.environmentVariables", sc)

		if env := environment(); len(env) != 0 {
			t.Fatalf("environment after clearing it with %+v = %v, want none", sc, env)
		}
	}
}
