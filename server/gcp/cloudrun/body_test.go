package cloudrun

import (
	"reflect"
	"strings"
	"testing"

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
