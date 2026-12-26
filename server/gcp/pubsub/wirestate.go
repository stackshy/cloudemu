package pubsub

import gcppubsub "github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"

var _ gcppubsub.WireState = (*Handler)(nil)

// wireAttacher is the provider Pub/Sub mock, which hands messages it adds to
// this handler for delivery.
type wireAttacher interface {
	AttachWireState(ws gcppubsub.WireState)
}

// DropDeliveries drops the trigger deliveries of a state that was replaced.
func (h *Handler) DropDeliveries() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.stopTriggersLocked()
}
