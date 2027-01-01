package memstore

import (
	"encoding/json"
	"errors"
	"testing"
)

type frozenValue struct{ N int }

func (v *frozenValue) Clone() *frozenValue { c := *v; return &c }

// TestFreezeCopiesValuesWithoutClone: values without a Clone may be edited in
// place, so the view holds copies of them.
func TestFreezeCopiesValuesWithoutClone(t *testing.T) {
	s := New[map[string]string]()
	s.Set("a", map[string]string{"k": "before"})

	f := s.Freeze()

	s.Update("a", func(v map[string]string) map[string]string { v["k"] = "after"; return v })

	if raw, err := json.Marshal(f); err != nil || string(raw) != `{"a":{"k":"before"}}` {
		t.Fatalf("the view is %s (%v), want the value from before the edit", raw, err)
	}
}

// TestFreezeUnchangedByWrites: a frozen view keeps what the store held, whatever
// is written while it is encoded, and Thaw reads its JSON back.
func TestFreezeUnchangedByWrites(t *testing.T) {
	s := New[*frozenValue]()
	s.Set("a", &frozenValue{N: 1})
	s.Set("b", &frozenValue{N: 2})

	f := s.Freeze()
	done := make(chan struct{})

	go func() {
		defer close(done)

		for range 100 {
			s.Update("a", func(v *frozenValue) *frozenValue { v.N++; return v })
			s.Set("c", &frozenValue{N: 3})
			s.Delete("c")
		}

		s.Delete("b")
	}()

	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}

	<-done

	if again, err := json.Marshal(f); err != nil || string(again) != string(raw) || string(raw) != `{"a":{"N":1},"b":{"N":2}}` {
		t.Fatalf("the view is %s, then %s (%v); want what the store held", raw, again, err)
	}

	var read Frozen
	if err := json.Unmarshal(raw, &read); err != nil {
		t.Fatal(err)
	}

	back := New[*frozenValue]()
	if err := errors.Join(back.Thaw(Frozen{}), back.Thaw(read)); err != nil {
		t.Fatal(err)
	}

	if v, ok := back.Get("b"); !ok || v.N != 2 || back.Len() != 2 {
		t.Fatalf("thawed store = %v", back.All())
	}
}

// TestFreezeZeroIsNoStore: only an unset view is left out by omitzero; one of
// an empty store is kept.
func TestFreezeZeroIsNoStore(t *testing.T) {
	type state struct {
		Unset Frozen `json:"unset,omitzero"`
		Empty Frozen `json:"empty,omitzero"`
	}

	if raw, err := json.Marshal(state{Empty: New[*frozenValue]().Freeze()}); err != nil || string(raw) != `{"empty":{}}` {
		t.Fatalf("state = %s (%v), want {\"empty\":{}}", raw, err)
	}
}
