package armdeployments

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
)

var (
	errGone    = cerrors.New(cerrors.NotFound, "not found")
	errOffline = cerrors.New(cerrors.Unavailable, "disk offline")
)

func whatIf(t *testing.T, in *driver.WhatIfInput) []driver.WhatIfChange {
	t.Helper()

	res, err := New().WhatIf(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}

	if res.Status != "Succeeded" {
		t.Errorf("status = %q, want Succeeded", res.Status)
	}

	return res.Properties.Changes
}

func TestWhatIfPlannedResources(t *testing.T) {
	stored := func() map[string]any {
		return map[string]any{"location": "eastus", "tags": map[string]any{"a": "1"}, "etag": "W/1"}
	}
	desired := map[string]any{"location": "East US", "tags": map[string]any{"a": "2"}}
	notYet := errors.New("reads a resource that is not deployed")

	for _, tc := range []struct {
		name   string
		in     driver.PlannedResource
		change string
		reason string
		delta  []driver.PropertyChange
		after  map[string]any
	}{
		{
			name: "missing", in: driver.PlannedResource{ReadErr: errGone, Desired: desired}, change: "Create",
			after: map[string]any{
				"id": "/r", "name": "r", "type": "T/t", "apiVersion": "v1", "location": "East US", "tags": map[string]any{"a": "2"},
			},
		},
		{
			name: "missing, body not evaluated", in: driver.PlannedResource{ReadErr: errGone, DesiredErr: notYet},
			change: "Create",
		},
		{
			name: "changed", in: driver.PlannedResource{Before: stored(), Desired: desired}, change: "Modify",
			delta: []driver.PropertyChange{{Path: "tags.a", PropertyChangeType: "Modify", Before: "1", After: "2"}},
			after: map[string]any{"location": "East US", "tags": map[string]any{"a": "2"}, "etag": "W/1", "apiVersion": "v1"},
		},
		{
			name: "same", in: driver.PlannedResource{Before: stored(), Desired: map[string]any{"location": "East US"}},
			change: "NoChange",
			after:  map[string]any{"location": "East US", "tags": map[string]any{"a": "1"}, "etag": "W/1", "apiVersion": "v1"},
		},
		{
			name: "body not evaluated", in: driver.PlannedResource{Before: stored(), DesiredErr: notYet},
			change: "Deploy",
		},
		{
			name:   "read failed",
			in:     driver.PlannedResource{ReadErr: errOffline, Desired: desired},
			change: "Unsupported", reason: "The current state of the resource could not be read: disk offline",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.ID, in.Name, in.Type, in.APIVersion = "/r", "r", "T/t", "v1"

			got := whatIf(t, &driver.WhatIfInput{Planned: []driver.PlannedResource{in}})
			want := driver.WhatIfChange{
				ResourceID: "/r", ChangeType: tc.change, Before: in.Before, After: tc.after, Delta: tc.delta, UnsupportedReason: tc.reason,
			}

			if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
				t.Errorf("changes = %+v\nwant %+v", got, want)
			}

			if in.Before != nil && !reflect.DeepEqual(in.Before, stored()) {
				t.Errorf("the preview changed the input: %v", in.Before)
			}
		})
	}
}

// TestWhatIfExpandedDeployment: a nested deployment is reported through the
// resources it deploys.
func TestWhatIfExpandedDeployment(t *testing.T) {
	got := whatIf(t, &driver.WhatIfInput{Planned: []driver.PlannedResource{
		{ID: "/nested", Expanded: true}, {ID: "/inner", ReadErr: errGone},
	}})

	if len(got) != 1 || got[0].ResourceID != "/inner" {
		t.Errorf("changes = %+v, want only /inner", got)
	}
}

func TestWhatIfUndeclaredResources(t *testing.T) {
	before := map[string]any{"location": "eastus"}
	existing := []driver.ExistingResource{
		{ID: "/free", Before: before},
		{ID: "/locked", Before: before, Locked: true},
		{ID: "/gone", ReadErr: errGone},
		{ID: "/failing", ReadErr: errOffline},
	}

	for mode, want := range map[string][]string{
		"":            {"Ignore", "Ignore", "Ignore", "Unsupported"},
		"Incremental": {"Ignore", "Ignore", "Ignore", "Unsupported"},
		"Complete":    {"Delete", "Ignore", "Delete", "Unsupported"},
		"complete":    {"Delete", "Ignore", "Delete", "Unsupported"},
	} {
		t.Run("mode "+mode, func(t *testing.T) {
			got := whatIf(t, &driver.WhatIfInput{Mode: mode, Undeclared: existing})
			if len(got) != len(existing) {
				t.Fatalf("changes = %+v, want %d", got, len(existing))
			}

			for i := range got {
				if got[i].ResourceID != existing[i].ID || got[i].ChangeType != want[i] {
					t.Errorf("%s = %s, want %s %s", got[i].ResourceID, got[i].ChangeType, existing[i].ID, want[i])
				}

				if !reflect.DeepEqual(got[i].Before, existing[i].Before) {
					t.Errorf("%s before = %v, want %v", got[i].ResourceID, got[i].Before, existing[i].Before)
				}
			}
		})
	}
}

// TestWhatIfResourceIDOnly: the short format keeps the ids, the change types
// and the reason of an unsupported one.
func TestWhatIfResourceIDOnly(t *testing.T) {
	got := whatIf(t, &driver.WhatIfInput{
		ResultFormat: "resourceidonly",
		Planned: []driver.PlannedResource{
			{ID: "/r", Before: map[string]any{"a": "1"}, Desired: map[string]any{"a": "2"}},
			{ID: "/bad", ReadErr: errOffline},
		},
		Undeclared: []driver.ExistingResource{{ID: "/u", Before: map[string]any{"a": "1"}}},
	})

	want := []driver.WhatIfChange{
		{ResourceID: "/r", ChangeType: "Modify"},
		{ResourceID: "/bad", ChangeType: "Unsupported", UnsupportedReason: "The current state of the resource could not be read: disk offline"},
		{ResourceID: "/u", ChangeType: "Ignore"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("changes = %+v\nwant %+v", got, want)
	}
}

func TestWhatIfDelta(t *testing.T) {
	const before = `{
		"location": "eastus",
		"tags": {"keep": "1", "drop": "2"},
		"sku": {"name": "S1", "capacity": 2, "tier": "Standard"},
		"properties": {
			"same": [1, 2], "grown": ["a"], "shrunk": ["a", "b"], "items": [{"name": "x", "size": 1, "id": "server-side"}],
			"kind": {"a": 1}, "provisioningState": "Succeeded"
		}
	}`

	for _, tc := range []struct {
		name, desired, want string
	}{
		{"nothing set", `{}`, `null`},
		{"location ignores case and spaces", `{"location": "East US"}`, `null`},
		{"location", `{"location": "westus"}`, `[{"path":"location","propertyChangeType":"Modify","before":"eastus","after":"westus"}]`},
		{"key case", `{"SKU": {"NAME": "S1"}}`, `null`},
		{"equal numbers", `{"sku": {"capacity": 2.0}}`, `null`},
		{"nested value", `{"sku": {"capacity": 3}}`, `[{"path":"sku.capacity","propertyChangeType":"Modify","before":2,"after":3}]`},
		{"new value", `{"sku": {"family": "F"}}`, `[{"path":"sku.family","propertyChangeType":"Create","after":"F"}]`},
		{"new null", `{"zones": null}`, `null`},
		{"tags are replaced", `{"tags": {"keep": "1"}}`, `[{"path":"tags.drop","propertyChangeType":"Delete","before":"2"}]`},
		{"same array", `{"properties": {"same": [1, 2]}}`, `null`},
		{
			"longer array", `{"properties": {"grown": ["a", "b"]}}`,
			`[{"path":"properties.grown","propertyChangeType":"Array","children":[{"path":"1","propertyChangeType":"Create","after":"b"}]}]`,
		},
		{
			"shorter array", `{"properties": {"shrunk": ["a"]}}`,
			`[{"path":"properties.shrunk","propertyChangeType":"Array","children":[{"path":"1","propertyChangeType":"Delete","before":"b"}]}]`,
		},
		{"object in an array, read-only member left out", `{"properties": {"items": [{"name": "x", "size": 1}]}}`, `null`},
		{
			"object in an array", `{"properties": {"items": [{"name": "x", "size": 2}]}}`,
			`[{"path":"properties.items","propertyChangeType":"Array","children":[{"path":"0","propertyChangeType":"Modify",` +
				`"before":{"id":"server-side","name":"x","size":1},"after":{"name":"x","size":2}}]}]`,
		},
		{
			"other type", `{"properties": {"kind": "text"}}`,
			`[{"path":"properties.kind","propertyChangeType":"Modify","before":{"a":1},"after":"text"}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stored, desired map[string]any
			if err := errors.Join(json.Unmarshal([]byte(before), &stored), json.Unmarshal([]byte(tc.desired), &desired)); err != nil {
				t.Fatal(err)
			}

			got := whatIf(t, &driver.WhatIfInput{Planned: []driver.PlannedResource{
				{ID: "/r", Before: stored, Desired: desired},
			}})

			b, err := json.Marshal(got[0].Delta)
			if err != nil {
				t.Fatal(err)
			}

			if string(b) != tc.want {
				t.Errorf("delta = %s\nwant    %s", b, tc.want)
			}

			change := "NoChange"
			if tc.want != "null" {
				change = "Modify"
			}

			if got[0].ChangeType != change {
				t.Errorf("change type = %s, want %s", got[0].ChangeType, change)
			}
		})
	}
}
