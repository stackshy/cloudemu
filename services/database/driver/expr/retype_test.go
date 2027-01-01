package expr

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestRetypeItemReconstructsNumbers pins that RetypeItem rebuilds every tagged
// Number, recursing through nested maps and lists, and leaves other values
// unchanged.
func TestRetypeItemReconstructsNumbers(t *testing.T) {
	item := map[string]any{
		"pk":     "k1",
		"big":    map[string]any{NumberJSONTag: "123456789012345678901234567890"},
		"nested": map[string]any{"inner": map[string]any{NumberJSONTag: "42"}},
		"list":   []any{map[string]any{NumberJSONTag: "7"}, "s"},
	}

	got := RetypeItem(item)

	if got["pk"] != "k1" {
		t.Fatalf("pk = %#v, want unchanged string", got["pk"])
	}

	if got["big"] != Number("123456789012345678901234567890") {
		t.Fatalf("big = %#v, want exact-decimal Number", got["big"])
	}

	m, ok := got["nested"].(map[string]any)
	if !ok || m["inner"] != Number("42") {
		t.Fatalf("nested number not retyped: %#v", got["nested"])
	}

	l, ok := got["list"].([]any)
	if !ok || l[0] != Number("7") || l[1] != "s" {
		t.Fatalf("list number not retyped: %#v", got["list"])
	}
}

// TestTagItemSurvivesJSON sends binaries and sets through plain JSON and back,
// at the top of an item and nested in it.
func TestTagItemSurvivesJSON(t *testing.T) {
	values := map[string]any{
		"b": []byte("hello"), "empty": []byte{}, "ss": StringSet{"a", "b"},
		"ns": NumberSet{"123456789012345678901234567890", "1.50"}, "bs": BinarySet{[]byte("x"), []byte("y")},
	}
	item := map[string]any{
		"s": "aGVsbG8=", "n": Number("5"), "m": values, "l": []any{[]byte("z"), StringSet{"c"}, []any{NumberSet{"7"}}},
	}

	for k, v := range values {
		item[k] = v
	}

	data, err := json.Marshal(TagItem(item))
	if err != nil {
		t.Fatal(err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}

	if got := RetypeItem(decoded); !reflect.DeepEqual(got, item) {
		t.Errorf("item after JSON = %#v, want %#v", got, item)
	}
}

// TestRetypeItemKeepsWhatIsNoTag: the plain strings and lists of an older
// state file stay as they are, and so does a map that only looks like a tag.
func TestRetypeItemKeepsWhatIsNoTag(t *testing.T) {
	item := map[string]any{
		"b": "aGVsbG8=", "ss": []any{"a", "b"},
		"notBase64": map[string]any{binaryJSONTag: "%"},
		"mixed":     map[string]any{stringSetJSONTag: []any{"a", true}},
		"twoKeys":   map[string]any{binaryJSONTag: "aGk=", "other": "x"},
	}

	if got := RetypeItem(item); !reflect.DeepEqual(got, item) {
		t.Errorf("item = %#v, want it unchanged", got)
	}

	if got := RetypeItem(nil); got != nil {
		t.Errorf("nil item = %#v, want nil", got)
	}
}
