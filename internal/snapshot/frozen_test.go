package snapshot_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// frozenFunc is a Frozen made of one function.
type frozenFunc func(e *snapshot.Encoder) error

func (f frozenFunc) Encode(_ context.Context, e *snapshot.Encoder) error { return f(e) }

func encode(t *testing.T, f snapshot.Frozen) string {
	t.Helper()

	seg, err := snapshot.Encode(t.Context(), f, snapshot.BodyTable{})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	return string(seg.State)
}

// TestEncodedIsFrozen encodes twice with a write in between: both encodes
// give the state at the time of the snapshot.
func TestEncodedIsFrozen(t *testing.T) {
	state := map[string]string{"b": "<2>", "a": "1"}

	f, err := snapshot.Encoded(state)
	if err != nil {
		t.Fatal(err)
	}

	want, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}

	state["a"] = "changed"

	for range 2 {
		if got := encode(t, f); got != string(want) {
			t.Fatalf("state %s, want %s", got, want)
		}
	}
}

// TestEncodedRawMessage keeps bytes a store already encoded, and turns no
// bytes into null as encoding/json does.
func TestEncodedRawMessage(t *testing.T) {
	for in, want := range map[string]string{`{"k":"v"}`: `{"k":"v"}`, "": "null"} {
		var raw json.RawMessage
		if in != "" {
			raw = json.RawMessage(in)
		}

		f, err := snapshot.Encoded(raw)
		if err != nil {
			t.Fatal(err)
		}

		if got := encode(t, f); got != want {
			t.Errorf("Encoded(%q) = %s, want %s", in, got, want)
		}
	}

	if _, err := snapshot.Encoded(make(chan int)); err == nil {
		t.Error("Encoded accepted a value JSON cannot hold")
	}
}

// TestEncodeWantsOneState refuses a Frozen that writes no state or writes it
// twice: either would lose data without an error.
func TestEncodeWantsOneState(t *testing.T) {
	for name, f := range map[string]frozenFunc{
		"none": func(*snapshot.Encoder) error { return nil },
		"two": func(e *snapshot.Encoder) error {
			if err := e.State(1); err != nil {
				return err
			}

			return e.State(2)
		},
		"unencodable": func(e *snapshot.Encoder) error { return e.State(make(chan int)) },
	} {
		if seg, err := snapshot.Encode(t.Context(), f, snapshot.BodyTable{}); err == nil {
			t.Errorf("%s: Encode gave %s", name, seg.State)
		}
	}
}
