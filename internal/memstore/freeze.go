package memstore

import "encoding/json"

// Frozen is what a Store held at one moment, as a field of a service's saved
// state. Its JSON is that of Snapshot, made only when the state is encoded. The
// zero Frozen stands for a store that was not saved; tag the field omitzero.
type Frozen struct {
	items any             // the map[string]V of a Freeze, nil in a decoded one
	raw   json.RawMessage // the JSON a decoded one came from
}

// Freeze returns a view of the store that later writes do not change. Values
// with a Clone are shared, because writers replace them whole, so their size
// does not matter. Others may be edited in place and are copied.
func (s *Store[V]) Freeze() Frozen {
	if s.clone != nil {
		return Frozen{items: s.All()}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	return Frozen{items: CloneTree(s.items)}
}

// Thaw loads the values of a decoded Frozen, as LoadSnapshot does. One of no
// store changes nothing.
func (s *Store[V]) Thaw(f Frozen) error {
	if len(f.raw) == 0 {
		return nil
	}

	return s.LoadSnapshot(f.raw)
}

// IsZero reports a Frozen of no store.
func (f Frozen) IsZero() bool { return f.items == nil && f.raw == nil }

// MarshalJSON writes the values as an object keyed by id.
func (f Frozen) MarshalJSON() ([]byte, error) {
	if f.items != nil {
		return json.Marshal(f.items)
	}

	return json.Marshal(f.raw)
}

// UnmarshalJSON keeps the JSON for Thaw, which knows the type of the values.
func (f *Frozen) UnmarshalJSON(b []byte) error {
	f.raw = append(f.raw[:0], b...)

	return nil
}
