package eventarc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

func storageTrigger(change func(*driver.EventarcTriggerSpec)) *driver.EventarcTriggerSpec {
	t := &driver.EventarcTriggerSpec{
		EventFilters: []driver.EventarcFilter{
			{Attribute: "type", Value: "google.cloud.storage.object.v1.finalized"}, {Attribute: "bucket", Value: "b"},
		},
		Destination: &driver.EventarcDestination{CloudFunction: "f"},
	}
	change(t)

	return t
}

func TestNewEventarcTrigger(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()
	ref := driver.EventarcRef{Project: "p", Location: "us-central1", Kind: driver.EventarcTrigger, ID: "t"}

	trigger := storageTrigger(func(*driver.EventarcTriggerSpec) {})
	require.NoError(t, m.NewEventarcTrigger(ctx, ref, trigger))
	assert.Equal(t, "application/json", trigger.EventDataContentType)

	bad := ref
	bad.ID = "Bad_ID"
	require.ErrorContains(t, m.NewEventarcTrigger(ctx, bad, trigger), `invalid resource id "Bad_ID"`)

	for want, change := range map[string]func(*driver.EventarcTriggerSpec){
		"non-empty 'type' filter":   func(s *driver.EventarcTriggerSpec) { s.EventFilters = nil },
		"non-empty 'bucket' filter": func(s *driver.EventarcTriggerSpec) { s.EventFilters = s.EventFilters[:1] },
		"eventFilters[1].operator":  func(s *driver.EventarcTriggerSpec) { s.EventFilters[1].Operator = "like" },
		"too many eventFilters or labels": func(s *driver.EventarcTriggerSpec) {
			s.EventFilters = append(s.EventFilters, make([]driver.EventarcFilter, maxEventFilters)...)
		},
		"the only valid value is 1":    func(s *driver.EventarcTriggerSpec) { s.RetryPolicy = []byte(`{"maxAttempts":2}`) },
		"destination is required":      func(s *driver.EventarcTriggerSpec) { s.Destination = &driver.EventarcDestination{} },
		"exactly one destination type": func(s *driver.EventarcTriggerSpec) { s.Destination.Workflow = "w" },
		"destination.workflow must be": func(s *driver.EventarcTriggerSpec) {
			s.Destination = &driver.EventarcDestination{Workflow: "w"}
		},
		`invalid channel "c"`: func(s *driver.EventarcTriggerSpec) { s.Channel = "c" },
		"was not found":       func(s *driver.EventarcTriggerSpec) { s.Channel = "projects/p/locations/l/channels/c" },
		"can only be set for": func(s *driver.EventarcTriggerSpec) { s.Topic = "projects/p/topics/t" },
	} {
		assert.ErrorContains(t, m.NewEventarcTrigger(ctx, ref, storageTrigger(change)), want)
	}
}

func TestPatchEventarcTriggerChecksOnlyTheMask(t *testing.T) {
	m, _ := newTestMock()
	ctx := t.Context()

	// A trigger stored before the bucket rule existed.
	old := storageTrigger(func(s *driver.EventarcTriggerSpec) { s.EventFilters = s.EventFilters[:1] })
	change := &driver.EventarcTriggerSpec{ServiceAccount: "sa", Labels: map[string]string{"a": "b"}}

	next, err := m.PatchEventarcTrigger(ctx, old, change, []string{"serviceAccount"})
	require.NoError(t, err)
	assert.Equal(t, "sa", next.ServiceAccount)
	assert.Empty(t, next.Labels)
	assert.Equal(t, old.Destination, next.Destination)

	_, err = m.PatchEventarcTrigger(ctx, old, old, []string{"eventFilters"})
	require.ErrorContains(t, err, "'bucket' filter")

	_, err = m.PatchEventarcTrigger(ctx, old, change, []string{"uid"})
	require.ErrorContains(t, err, `invalid update_mask field "uid"`)

	_, err = m.PatchEventarcTrigger(ctx, old, change, []string{"destination"})
	require.ErrorContains(t, err, "destination is required")
}
