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

// wireState is the persisted form of the handler maps. Outstanding leases are
// not kept: after a restart an unacked message is redelivered, the same
// at-least-once outcome as a lapsed ack deadline.
type wireState struct {
	Subs      map[string]*wireSub  `json:"subscriptions,omitempty"`
	Snapshots map[string]*wireSnap `json:"snapshots,omitempty"`
	Counter   uint64               `json:"counter,omitempty"`
}

type wireSub struct {
	Config           subscription `json:"config"`
	Topic            string       `json:"topic"`
	CreateTime       time.Time    `json:"createTime"`
	Acked            map[int]bool `json:"acked,omitempty"`
	DeliveryAttempts map[int]int  `json:"deliveryAttempts,omitempty"`
	IAM              *iamPolicy   `json:"iam,omitempty"`

	NotBefore map[int]time.Time `json:"notBefore,omitempty"`
	Start     int               `json:"start,omitempty"`
	End       *int              `json:"end,omitempty"`
	Trigger   string            `json:"trigger,omitempty"`
}

type wireSnap struct {
	Topic      string            `json:"topic"`
	Acked      map[int]bool      `json:"acked,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	CreateTime time.Time         `json:"createTime"`
	ExpireTime time.Time         `json:"expireTime"`
	IAM        *iamPolicy        `json:"iam,omitempty"`
}

// ExportWire serializes the subscriptions and snapshots this handler
// holds.
func (h *Handler) ExportWire() (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	ws := wireState{
		Subs:      make(map[string]*wireSub, len(h.subs)),
		Snapshots: make(map[string]*wireSnap, len(h.snapshots)),
		Counter:   h.ackCounter.Load(),
	}

	for k, s := range h.subs {
		ws.Subs[k] = &wireSub{
			Config: s.cfg, Topic: s.topic, CreateTime: s.createTime,
			Acked: s.acked, DeliveryAttempts: s.deliveryAttempts, IAM: s.iam,
			NotBefore: s.notBefore, Start: s.start, End: s.end, Trigger: s.trigger,
		}
	}

	for k, s := range h.snapshots {
		ws.Snapshots[k] = &wireSnap{
			Topic: s.topic, Acked: s.acked, Labels: s.labels, CreateTime: s.createTime, ExpireTime: s.expireTime, IAM: s.iam,
		}
	}

	return json.Marshal(ws)
}

// ImportWire replaces the handler maps with a previously exported state.
func (h *Handler) ImportWire(data json.RawMessage) error {
	var ws wireState
	if err := json.Unmarshal(data, &ws); err != nil {
		return err
	}

	subs := make(map[string]*subState, len(ws.Subs))

	for k, s := range ws.Subs {
		// The filter was validated at create, so a parse error cannot occur for
		// state this handler exported.
		filter, _ := parseFilter(s.Config.Filter)

		subs[k] = &subState{
			cfg: s.Config, topic: s.Topic, createTime: s.CreateTime, iam: s.IAM, filter: filter,
			acked: orEmpty(s.Acked), deliveryAttempts: orEmpty(s.DeliveryAttempts),
			outstanding: make(map[string]*lease), notBefore: orEmpty(s.NotBefore), start: s.Start, end: s.End, trigger: s.Trigger,
		}
	}

	snaps := make(map[string]*snapState, len(ws.Snapshots))

	for k, s := range ws.Snapshots {
		snaps[k] = &snapState{
			topic: s.Topic, acked: orEmpty(s.Acked), labels: s.Labels, createTime: s.CreateTime, expireTime: s.ExpireTime, iam: s.IAM,
		}
	}

	h.mu.Lock()
	h.stopTriggersLocked()
	h.subs, h.snapshots = subs, snaps
	h.ackCounter.Store(ws.Counter)
	h.mu.Unlock()

	return nil
}

func orEmpty[V any](m map[int]V) map[int]V {
	if m == nil {
		return make(map[int]V)
	}

	return m
}
