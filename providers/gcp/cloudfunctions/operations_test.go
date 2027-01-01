package cloudfunctions

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	testParent = "projects/p1/locations/us-central1"
	testName   = testParent + "/functions/hello"
)

func checkOperation(t *testing.T, start opdriver.Start, ok bool, verb string, gen driver.FunctionGeneration, stages int) {
	t.Helper()

	prefix := "operations/"
	if gen == driver.FunctionGen2 {
		prefix = testParent + "/operations/cf2-"
	}

	if !ok || !strings.HasPrefix(start.Name, prefix) || start.Parent != testParent || start.Type != verb ||
		start.Target != testName || start.Service != driver.FunctionOperationService {
		t.Errorf("%s = %+v, %v", verb, start, ok)
	}

	var detail driver.FunctionOperationDetail
	if err := json.Unmarshal(start.Detail, &detail); err != nil || detail.Generation != gen || len(detail.Stages) != stages {
		t.Errorf("%s detail = %s, %v", verb, start.Detail, err)
	}
}

// TestGen2Operations: a create and an update report the function as they left
// it, a delete reports nothing.
func TestGen2Operations(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())

	in := gen2Input()
	in.EventTrigger = &driver.Gen2EventTrigger{EventType: "google.cloud.pubsub.topic.v1.messagePublished"}

	created, err := m.CreateGen2Function(ctx, testName, in)
	requireNoError(t, err)

	patch := driver.Gen2Function{Description: "second"}
	updated, err := m.UpdateGen2Function(ctx, testName, patch, nil)
	requireNoError(t, err)

	deleted, err := m.DeleteGen2Function(ctx, testName)
	requireNoError(t, err)

	const stages = 3 // BUILD, SERVICE, TRIGGER

	start, ok := m.createGen2FunctionOperation(ctx, testName, in, created)
	checkOperation(t, start, ok, "create", driver.FunctionGen2, stages)

	start, ok = m.updateGen2FunctionOperation(ctx, testName, patch, nil, updated)
	checkOperation(t, start, ok, "update", driver.FunctionGen2, stages)

	var result driver.Gen2Function

	requireNoError(t, json.Unmarshal(start.Result, &result))
	assertEqual(t, "second", result.Description)
	assertEqual(t, 2, result.Revision)

	start, ok = m.deleteGen2FunctionOperation(ctx, testName, deleted)
	checkOperation(t, start, ok, "delete", driver.FunctionGen2, stages)
	assertEqual(t, 0, len(start.Result))
}

func TestGen1Operations(t *testing.T) {
	ctx := t.Context()
	m := New(config.NewOptions())
	meta := driver.Gen1Metadata{Description: "first"}

	if _, ok := m.putGen1MetadataOperation(ctx, testName, meta); ok {
		t.Error("an operation on a function that does not exist")
	}

	_, err := m.CreateFunction(ctx, driver.FunctionConfig{Name: "hello", Runtime: "python312"})
	requireNoError(t, err)
	requireNoError(t, m.PutGen1Metadata(ctx, testName, meta))

	start, ok := m.putGen1MetadataOperation(ctx, testName, meta)
	checkOperation(t, start, ok, "create", driver.FunctionGen1, 0)

	requireNoError(t, m.BumpGen1Metadata(ctx, testName, driver.Gen1Metadata{}, nil))

	start, ok = m.bumpGen1MetadataOperation(ctx, testName, driver.Gen1Metadata{}, nil)
	checkOperation(t, start, ok, "update", driver.FunctionGen1, 0)

	var result driver.FunctionGen1Result

	requireNoError(t, json.Unmarshal(start.Result, &result))
	assertEqual(t, "python312", result.Info.Runtime)
	assertEqual(t, "first", result.Metadata.Description)
	assertEqual(t, int64(2), result.Metadata.Version)

	start, ok = m.deleteGen1MetadataOperation(ctx, testName)
	checkOperation(t, start, ok, "delete", driver.FunctionGen1, 0)
	assertEqual(t, 0, len(start.Result))
}
