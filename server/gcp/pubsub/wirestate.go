package pubsub

import (
	"encoding/json"
	"time"

	gcppubsub "github.com/stackshy/cloudemu/v2/providers/gcp/pubsub"
)

var _ gcppubsub.WireState = (*Handler)(nil)

// wireAttacher is the provider Pub/Sub mock: it carries this handler's native
// state in its snapshot so serve --persist keeps it across a restart.
type wireAttacher interface {
	AttachWireState(ws gcppubsub.WireState) error
}

// wireState is the persisted form of the snapshots.
type wireState struct {
	Snapshots map[string]*wireSnap `json:"snapshots,omitempty"`
}

type wireSnap struct {
	Topic      string            `json:"topic"`
	Acked      map[int]bool      `json:"acked,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	CreateTime time.Time         `json:"createTime"`
	ExpireTime time.Time         `json:"expireTime"`
	IAM        *iamPolicy        `json:"iam,omitempty"`
}

// ExportWire serializes the snapshots this handler holds.
func (h *Handler) ExportWire() (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	ws := wireState{Snapshots: make(map[string]*wireSnap, len(h.snapshots))}

	for k, s := range h.snapshots {
		ws.Snapshots[k] = &wireSnap{
			Topic: s.topic, Acked: s.acked, Labels: s.labels, CreateTime: s.createTime, ExpireTime: s.expireTime, IAM: s.iam,
		}
	}

	return json.Marshal(ws)
}

// ImportWire replaces the snapshots with a previously exported state and drops
// the trigger deliveries of the old one.
func (h *Handler) ImportWire(data json.RawMessage) error {
	var ws wireState
	if err := json.Unmarshal(data, &ws); err != nil {
		return err
	}

	snaps := make(map[string]*snapState, len(ws.Snapshots))

	for k, s := range ws.Snapshots {
		if s.Acked == nil {
			s.Acked = map[int]bool{}
		}

		snaps[k] = &snapState{
			topic: s.Topic, acked: s.Acked, labels: s.Labels, createTime: s.CreateTime, expireTime: s.ExpireTime, iam: s.IAM,
		}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	h.stopTriggersLocked()
	h.snapshots = snaps

	return nil
}
