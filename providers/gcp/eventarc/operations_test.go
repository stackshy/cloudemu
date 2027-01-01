package eventarc

import (
	"encoding/json"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const opParent = "projects/p/locations/europe-west4"

func opRef(kind, id string) driver.EventarcRef {
	return driver.EventarcRef{Project: "p", Location: "europe-west4", Kind: kind, ID: id}
}

func checkStart(t *testing.T, start *opdriver.Start, ok bool, verb string, ref driver.EventarcRef) {
	t.Helper()

	if !ok || start.Service != driver.EventarcOperationService || start.Parent != opParent || start.Type != verb ||
		start.Target != ref.Name() || start.Result == nil || !strings.HasPrefix(start.Name, opParent+"/operations/") {
		t.Errorf("start = %+v, %v; want verb %s on %s", start, ok, verb, ref.Name())
	}
}

func triggerWrite(verb string) driver.EventarcTriggerWrite {
	return driver.EventarcTriggerWrite{
		Ref: opRef(driver.EventarcTrigger, "t1"), Verb: verb,
		Rule: driver.Rule{
			Name: "t1", EventBus: "bus", EventPattern: `{"type":["a"]}`, State: "ENABLED",
			Targets: []driver.Target{{ID: "t1", ARN: "run"}},
		},
	}
}

func TestResourceOperations(t *testing.T) {
	m, _ := newTestMock()
	ctx, ref := t.Context(), opRef(driver.EventarcChannel, "ch1")

	res, err := m.CreateEventarcResource(ctx, ref, map[string]any{}, false)
	if err != nil {
		t.Fatal(err)
	}

	start, ok := m.createEventarcResourceOperation(ctx, ref, nil, false, res)
	checkStart(t, &start, ok, "create", ref)

	var got driver.EventarcResource
	if err := json.Unmarshal(start.Result, &got); err != nil || got.Ref != ref {
		t.Errorf("result = %s, %v; want the channel", start.Result, err)
	}

	start, ok = m.updateEventarcResourceOperation(ctx, ref, nil, nil, false, res)
	checkStart(t, &start, ok, "update", ref)

	start, ok = m.deleteEventarcResourceOperation(ctx, ref, "", false, res)
	checkStart(t, &start, ok, "delete", ref)

	config := opRef(driver.EventarcGoogleChannelConfig, "")
	if start, ok = m.updateEventarcResourceOperation(ctx, config, nil, nil, false, res); ok {
		t.Errorf("the synchronous channel config update left %+v", start)
	}
}

func TestEventarcTriggerWrites(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	_, err := m.CreateEventBus(ctx, driver.EventBusConfig{Name: "bus"})
	if err != nil {
		t.Fatal(err)
	}

	dry := triggerWrite("create")
	dry.ValidateOnly = true

	rule, err := m.PutEventarcTrigger(ctx, dry)
	if err != nil {
		t.Fatal(err)
	}

	if rule.Name != "t1" {
		t.Errorf("rule = %+v, want t1", rule)
	}

	if _, err = m.GetRule(ctx, "bus", "t1"); !cerrors.IsNotFound(err) {
		t.Fatalf("validateOnly stored the trigger: %v", err)
	}

	write := triggerWrite("create")
	rule, err = m.PutEventarcTrigger(ctx, write)
	if err != nil {
		t.Fatal(err)
	}

	if len(rule.Targets) != 1 {
		t.Errorf("targets = %+v, want one", rule.Targets)
	}

	start, ok := m.putEventarcTriggerOperation(ctx, write, rule)
	checkStart(t, &start, ok, "create", write.Ref)

	write = triggerWrite("update")
	start, ok = m.putEventarcTriggerOperation(ctx, write, rule)
	checkStart(t, &start, ok, "update", write.Ref)

	del := driver.EventarcTriggerDelete{Ref: write.Ref, EventBus: "bus", ValidateOnly: true}
	_, err = m.DeleteEventarcTrigger(ctx, del)
	if err != nil {
		t.Fatal(err)
	}

	del.ValidateOnly = false
	rule, err = m.DeleteEventarcTrigger(ctx, del)
	if err != nil {
		t.Fatal(err)
	}

	start, ok = m.deleteEventarcTriggerOperation(ctx, del, rule)
	checkStart(t, &start, ok, "delete", del.Ref)

	if _, err = m.DeleteEventarcTrigger(ctx, del); !cerrors.IsNotFound(err) {
		t.Fatalf("second delete: %v, want not found", err)
	}
}
