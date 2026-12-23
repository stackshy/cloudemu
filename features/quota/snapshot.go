package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

var _ snapshot.Snapshottable = (*Registry)(nil)

// registrySnapshot is the serialized state of a Registry. Of the built-in
// catalog only the applied values are stored, so a snapshot restored into a
// newer build keeps that build's catalog and defaults.
type registrySnapshot struct {
	Applied            map[string]float64            `json:"applied,omitempty"`
	Custom             map[string]Quota              `json:"custom,omitempty"`
	Resources          map[string]map[string]float64 `json:"resources,omitempty"`
	Tags               map[string]map[string]string  `json:"tags,omitempty"`
	Requests           []changeRecord                `json:"requests,omitempty"`
	TemplateAssociated bool                          `json:"templateAssociated,omitempty"`
	TemplateRequests   map[string]TemplateRequest    `json:"templateRequests,omitempty"`
}

// Snapshot captures the registry's state as JSON.
func (r *Registry) Snapshot(_ context.Context, _ bool) (json.RawMessage, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	snap := registrySnapshot{
		Applied:            make(map[string]float64),
		Custom:             make(map[string]Quota),
		Resources:          r.resources,
		Tags:               r.tags,
		TemplateAssociated: r.template.associated,
		TemplateRequests:   r.template.requests,
	}

	for k, q := range r.quotas {
		switch {
		case r.custom[k]:
			snap.Custom[k] = *q
		case q.Value != q.DefaultValue:
			snap.Applied[k] = q.Value
		}
	}

	for _, rec := range r.requests {
		snap.Requests = append(snap.Requests, *rec)
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("marshal quota snapshot: %w", err)
	}

	return raw, nil
}

// Restore replaces the registry's state with a snapshot's. An applied value for
// a quota this build does not have is dropped.
func (r *Registry) Restore(_ context.Context, data json.RawMessage) error {
	var snap registrySnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("unmarshal quota snapshot: %w", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.restoreQuotasLocked(&snap)

	r.resources = orEmpty(snap.Resources)
	r.tags = orEmpty(snap.Tags)
	r.template = template{associated: snap.TemplateAssociated, requests: orEmpty(snap.TemplateRequests)}

	r.requests = make([]*changeRecord, 0, len(snap.Requests))
	for i := range snap.Requests {
		r.requests = append(r.requests, &snap.Requests[i])
	}

	return nil
}

func (r *Registry) restoreQuotasLocked(snap *registrySnapshot) {
	maps.DeleteFunc(r.quotas, func(k string, _ *Quota) bool { return r.custom[k] })
	clear(r.custom)

	for k, q := range r.quotas {
		q.Value = q.DefaultValue

		if v, ok := snap.Applied[k]; ok {
			q.Value = v
		}
	}

	for k := range snap.Custom {
		q := snap.Custom[k]
		r.quotas[k] = &q
		r.custom[k] = true
	}
}

func orEmpty[V any](m map[string]V) map[string]V {
	if m == nil {
		return make(map[string]V)
	}

	return m
}
