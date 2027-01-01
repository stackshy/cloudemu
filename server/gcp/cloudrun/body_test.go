package cloudrun

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	provider "github.com/stackshy/cloudemu/v2/providers/gcp/cloudrun"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"

	run "google.golang.org/api/run/v2"
)

// TestBodyMessagesCoverSDK keeps the accepted body fields in step with Google's
// published types: every field of every message a request body can hold is known,
// and a field holding a message is checked against that message.
func TestBodyMessagesCoverSDK(t *testing.T) {
	seen := map[string]bool{}

	for name, typ := range map[string]reflect.Type{
		msgService:         reflect.TypeOf(run.GoogleCloudRunV2Service{}),
		msgJob:             reflect.TypeOf(run.GoogleCloudRunV2Job{}),
		msgRunJob:          reflect.TypeOf(run.GoogleCloudRunV2RunJobRequest{}),
		msgCancelExecution: reflect.TypeOf(run.GoogleCloudRunV2CancelExecutionRequest{}),
	} {
		checkMessage(t, name, typ, seen)
	}

	// Messages of Google's live v2 definition that the SDK in go.mod does not have yet.
	notInSDK := map[string]bool{
		"SandboxTemplate": true, "SandboxConfiguration": true, "WorkloadIdentityConfig": true, "AmbientNetworking": true,
		"BuildConfiguration": true, "WorkerConfiguration": true, "CloudBuildWorkerConfiguration": true,
		"BuildConfigurationDockerBuild": true, "BuildConfigurationBuildpacksBuild": true,
	}

	for name := range bodyMessages() {
		if !seen[name] && !notInSDK[name] {
			t.Errorf("message %s is reachable from no request body", name)
		}
	}
}

func checkMessage(t *testing.T, name string, typ reflect.Type, seen map[string]bool) {
	t.Helper()

	if seen[name] {
		return
	}

	seen[name] = true
	fields := messageFields(bodyMessages()[name])

	for i := range typ.NumField() {
		tag, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if tag == "" || tag == "-" {
			continue
		}

		nested, ok := fields[tag]
		if !ok {
			t.Errorf("%s.%s is missing", name, tag)
			continue
		}

		ft := typ.Field(i).Type
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice {
			ft = ft.Elem()
		}

		if ft.Kind() != reflect.Struct || ft.Name() == "ServerResponse" {
			if nested != "" {
				t.Errorf("%s.%s holds no message, the table says %s", name, tag, nested)
			}

			continue
		}

		if nested == "" {
			t.Errorf("%s.%s holds %s, which the table does not check", name, tag, ft.Name())
			continue
		}

		checkMessage(t, nested, ft, seen)
	}
}

// TestBodyFieldsAreMaskPaths keeps the update mask in step with the request
// body: a field the body accepts is a field a mask may name.
func TestBodyFieldsAreMaskPaths(t *testing.T) {
	m := provider.New(config.NewOptions())
	cfg := driver.ServiceConfig{Name: "web", Containers: []driver.Container{{Image: "i"}}}

	if _, err := m.CreateService(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}

	messages := bodyMessages()

	for prefix, msg := range map[string]string{"": msgService, "template.": "RevisionTemplate"} {
		for _, field := range strings.Fields(messages[msg]) {
			name, _, _ := strings.Cut(field, ":")
			cfg.UpdateMask, cfg.ValidateOnly = []string{prefix + name}, true

			if _, err := m.UpdateService(t.Context(), cfg); err != nil {
				t.Errorf("updateMask=%s%s: %v", prefix, name, err)
			}
		}
	}
}
