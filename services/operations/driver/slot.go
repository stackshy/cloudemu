package driver

import "context"

// Slot carries the record of a request's operation from the operation stage,
// under the driver call, back to the handler's codec. The server puts an empty
// one in the context of every request it dispatches, and the first operation
// of the request fills it.
//
// The methods accept a nil Slot, the slot of a library call. A Slot belongs to
// the goroutine that serves its request and has no lock.
type Slot struct{ op *Operation }

type slotKey struct{}

// WithSlot returns ctx with a fresh, empty slot. It hides a slot ctx already
// has, so a request dispatched inside another one never fills the outer slot.
func WithSlot(ctx context.Context) context.Context {
	return context.WithValue(ctx, slotKey{}, &Slot{})
}

// WithoutSlot returns ctx without its slot. A call that runs other long-running
// calls on the way, such as the delete of a group that deletes what is in it,
// passes it to them so the request gets the operation of the call itself.
func WithoutSlot(ctx context.Context) context.Context {
	return context.WithValue(ctx, slotKey{}, (*Slot)(nil))
}

// Nested reports whether ctx is one of WithoutSlot: its call runs on the way of
// another one, and no client is told of an operation it starts.
func Nested(ctx context.Context) bool {
	s, ok := ctx.Value(slotKey{}).(*Slot)

	return ok && s == nil
}

// SlotFrom returns the slot of ctx, or nil when it has none (a library call).
func SlotFrom(ctx context.Context) *Slot {
	s, _ := ctx.Value(slotKey{}).(*Slot)

	return s
}

// Fill puts op in the slot. It reports false, and changes nothing, when the
// slot is nil or already filled.
//
//nolint:gocritic // the slot keeps its own copy
func (s *Slot) Fill(op Operation) bool {
	if s == nil || s.op != nil {
		return false
	}

	s.op = &op

	return true
}

// Operation returns the record in the slot; ok is false when there is none.
func (s *Slot) Operation() (op Operation, ok bool) {
	if s == nil || s.op == nil {
		return Operation{}, false
	}

	return *s.op, true
}
