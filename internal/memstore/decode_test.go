package memstore

import (
	"encoding/json"
	"reflect"
	"testing"
)

type rawBase struct {
	Inner json.RawMessage
}

type rawValue struct {
	rawBase

	Raw    json.RawMessage
	Kept   json.RawMessage `json:",omitempty"`
	Ptr    *rawValue
	List   []rawValue
	ByName map[string]rawValue
	Anys   map[string]any
	Raws   map[string]json.RawMessage
}

// TestLoadSnapshotKeepsNilRaw: a value with nil raw fields comes back equal at
// every depth. A null that somebody stored, in a field with omitempty, in a map
// or inside a document, stays one.
func TestLoadSnapshotKeepsNilRaw(t *testing.T) {
	doc := json.RawMessage(`{"a":null}`)
	want := rawValue{
		Kept: json.RawMessage("null"),
		Ptr:  &rawValue{Raw: doc},
		List: []rawValue{{}, {Raw: doc}},
		ByName: map[string]rawValue{
			"empty": {}, "deep": {ByName: map[string]rawValue{"x": {}}},
		},
		Anys: map[string]any{"n": nil},
		Raws: map[string]json.RawMessage{"n": json.RawMessage("null")},
	}

	src, dst := New[rawValue](), New[rawValue]()
	src.Set("k", want)

	b, err := src.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if err := dst.LoadSnapshot(b); err != nil {
		t.Fatal(err)
	}

	if got, _ := dst.Get("k"); !reflect.DeepEqual(got, want) {
		t.Errorf("restored value = %+v, want %+v", got, want)
	}
}

func TestDecodeError(t *testing.T) {
	if err := Decode([]byte("{"), &rawValue{}); err == nil {
		t.Error("Decode accepted broken JSON")
	}
}
