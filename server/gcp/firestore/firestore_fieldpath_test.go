// Nested field-path updateMask behavior, driven by the real
// cloud.google.com/go/firestore SDK (REST client) against the emulator's GCP
// HTTP server. A dotted field path (e.g. "profile.age") addresses a nested
// field; before the fix the emulator treated it as a flat top-level key, so the
// nested write was silently dropped (data loss). These tests assert real
// Firestore semantics: the nested leaf is written, siblings are preserved, and a
// masked nested path absent from the write deletes only that leaf.
package firestore_test

import (
	"testing"

	gcpfirestore "cloud.google.com/go/firestore"
)

// nestedMap pulls out a nested map[string]any field from a snapshot payload.
func nestedMap(t *testing.T, data map[string]any, key string) map[string]any {
	t.Helper()

	m, ok := data[key].(map[string]any)
	if !ok {
		t.Fatalf("field %q is not a nested map: %#v", key, data[key])
	}

	return m
}

// TestDatabaseNestedFieldPathUpdate asserts that Update with a dotted field
// path writes the nested leaf, leaves sibling nested fields untouched, and that
// updating one nested key does not disturb another top-level nested map.
func TestDatabaseNestedFieldPathUpdate(t *testing.T) {
	ctx, client, _ := newDBClient(t, "people")

	doc := client.Collection("people").Doc("u1")

	if _, err := doc.Set(ctx, map[string]any{
		"name": "root",
		"profile": map[string]any{
			"age":  int64(30),
			"name": "alice",
		},
		"settings": map[string]any{
			"theme": "dark",
		},
	}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	// Dotted field path addresses profile.age (the data-loss repro).
	if _, err := doc.Update(ctx, []gcpfirestore.Update{{Path: "profile.age", Value: int64(31)}}); err != nil {
		t.Fatalf("Update nested: %v", err)
	}

	snap, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	data := snap.Data()

	profile := nestedMap(t, data, "profile")
	if profile["age"] != int64(31) {
		t.Errorf("profile.age=%v want 31 (nested write was dropped)", profile["age"])
	}

	// Sibling nested field untouched.
	if profile["name"] != "alice" {
		t.Errorf("profile.name=%v want alice (sibling nested field must survive)", profile["name"])
	}

	// Untouched top-level nested map preserved.
	settings := nestedMap(t, data, "settings")
	if settings["theme"] != "dark" {
		t.Errorf("settings.theme=%v want dark (unmasked field must survive)", settings["theme"])
	}

	// Top-level field preserved.
	if data["name"] != "root" {
		t.Errorf("name=%v want root", data["name"])
	}
}

// TestDatabaseNestedFieldPathCreatesIntermediate asserts a dotted path writes
// through into a newly created nested map when the intermediate is absent.
func TestDatabaseNestedFieldPathCreatesIntermediate(t *testing.T) {
	ctx, client, _ := newDBClient(t, "people")

	doc := client.Collection("people").Doc("u2")

	if _, err := doc.Set(ctx, map[string]any{"name": "root"}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	// address.city addresses a nested leaf under a not-yet-existing map.
	if _, err := doc.Update(ctx, []gcpfirestore.Update{
		{Path: "address.city", Value: "Berlin"},
	}); err != nil {
		t.Fatalf("Update nested (new intermediate): %v", err)
	}

	snap, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	data := snap.Data()

	addr := nestedMap(t, data, "address")
	if addr["city"] != "Berlin" {
		t.Errorf("address.city=%v want Berlin (intermediate map must be created)", addr["city"])
	}

	if data["name"] != "root" {
		t.Errorf("name=%v want root", data["name"])
	}
}

// TestDatabaseNestedFieldPathDelete asserts that deleting a nested field via a
// dotted path removes only that leaf and preserves its siblings.
func TestDatabaseNestedFieldPathDelete(t *testing.T) {
	ctx, client, _ := newDBClient(t, "people")

	doc := client.Collection("people").Doc("u3")

	if _, err := doc.Set(ctx, map[string]any{
		"profile": map[string]any{
			"age":  int64(30),
			"name": "alice",
		},
	}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	// Delete just profile.age; the mask carries "profile.age" but the write
	// omits the value, which must delete only that nested leaf.
	if _, err := doc.Update(ctx, []gcpfirestore.Update{
		{Path: "profile.age", Value: gcpfirestore.Delete},
	}); err != nil {
		t.Fatalf("Update (nested delete): %v", err)
	}

	snap, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	profile := nestedMap(t, snap.Data(), "profile")

	if _, present := profile["age"]; present {
		t.Errorf("profile.age still present after nested delete: %#v", profile)
	}

	if profile["name"] != "alice" {
		t.Errorf("profile.name=%v want alice (sibling must survive nested delete)", profile["name"])
	}
}

// TestDatabaseTopLevelUpdateStillWorks guards the pre-existing #639 behavior:
// a single-segment masked update writes the field and preserves unmasked ones.
func TestDatabaseTopLevelUpdateStillWorks(t *testing.T) {
	ctx, client, _ := newDBClient(t, "people")

	doc := client.Collection("people").Doc("u4")

	if _, err := doc.Set(ctx, map[string]any{"keep": "original", "change": "old"}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	if _, err := doc.Update(ctx, []gcpfirestore.Update{{Path: "change", Value: "new"}}); err != nil {
		t.Fatalf("Update: %v", err)
	}

	snap, err := doc.Get(ctx)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	data := snap.Data()

	if data["change"] != "new" {
		t.Errorf("change=%v want new", data["change"])
	}

	if data["keep"] != "original" {
		t.Errorf("keep=%v want original (unmasked top-level field must survive)", data["keep"])
	}
}

// TestQueryQuotedFieldPaths asserts that every query clause resolves the
// backtick-quoted field paths the SDK sends for names that are not simple
// identifiers, including escaped backticks and backslashes.
func TestQueryQuotedFieldPaths(t *testing.T) {
	ctx, client, _ := newDBClient(t)
	coll := client.Collection("quoted")

	for _, name := range []string{"my-field", "a.b", "tick`y", `back\slash`} {
		t.Run(name, func(t *testing.T) {
			path := gcpfirestore.FieldPath{name}
			nested := gcpfirestore.FieldPath{"m", name}

			for id, n := range map[string]int{"d1": 1, "d2": 2} {
				data := map[string]any{name: n, "m": map[string]any{name: n}}
				if _, err := coll.Doc(id).Set(ctx, data); err != nil {
					t.Fatalf("Set %s: %v", id, err)
				}
			}

			if _, err := coll.Doc("other").Set(ctx, map[string]any{"n": 1}); err != nil {
				t.Fatalf("Set other: %v", err)
			}

			for what, tc := range map[string]struct {
				q    gcpfirestore.Query
				want string
			}{
				"where":        {coll.WherePath(path, "==", 2), "d2"},
				"where nested": {coll.WherePath(nested, "==", 2), "d2"},
				"inequality":   {coll.WherePath(path, ">", 0), "d1 d2"},
				"orderBy":      {coll.OrderByPath(path, gcpfirestore.Desc), "d2 d1"},
				"startAt":      {coll.OrderByPath(nested, gcpfirestore.Asc).StartAt(2), "d2"},
			} {
				if got := readIDs(t, tc.q); got != tc.want {
					t.Errorf("%s = %q, want %q", what, got, tc.want)
				}
			}

			docs, err := coll.WherePath(path, "==", 2).SelectPaths(path).Documents(ctx).GetAll()
			if err != nil || len(docs) != 1 {
				t.Fatalf("select = %d documents, err %v, want 1", len(docs), err)
			}

			if data := docs[0].Data(); len(data) != 1 || data[name] != int64(2) {
				t.Errorf("select = %v, want only %q", data, name)
			}

			q := coll.Query
			res, err := q.NewAggregationQuery().WithSumPath(path, "sum").WithAvgPath(path, "avg").Get(ctx)
			if err != nil {
				t.Fatalf("aggregate: %v", err)
			}

			if sum, avg := aggInteger(t, res, "sum"), aggDouble(t, res, "avg"); sum != 3 || avg != 1.5 {
				t.Errorf("sum, avg = %d, %v, want 3, 1.5", sum, avg)
			}
		})
	}
}
