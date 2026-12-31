package servicequotas

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

var _ snapshot.Snapshottable = (*Mock)(nil)

// sqSnapshot is the state of a region. Of the built-in quotas only the applied
// values are stored, so a snapshot keeps the catalog and defaults of the build
// that restores it.
type sqSnapshot struct {
	Quotas           map[string]driver.Quota           `json:"quotas,omitempty"`
	Applied          map[string]float64                `json:"applied,omitempty"`
	Resources        map[string]map[string]float64     `json:"resources,omitempty"`
	Tags             map[string]map[string]string      `json:"tags,omitempty"`
	Requests         []changeRecord                    `json:"requests,omitempty"`
	TemplateOn       bool                              `json:"templateAssociated,omitempty"`
	TemplateRequests map[string]driver.TemplateRequest `json:"templateRequests,omitempty"`
	ReviewDelay      *time.Duration                    `json:"reviewDelay,omitempty"`
}

// Snapshot captures the quotas set over the built-in ones, the applied values,
// the tags, every request and the request template. The built-in quotas are not
// state.
func (m *Mock) Snapshot(_ context.Context, _ snapshot.Options) (snapshot.Frozen, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return snapshot.Encoded(sqSnapshot{
		Quotas:           m.custom,
		Applied:          m.applied,
		Resources:        m.resources,
		Tags:             m.tags,
		Requests:         m.requests,
		TemplateOn:       m.templateOn,
		TemplateRequests: m.templateRequests,
		ReviewDelay:      m.reviewDelay,
	})
}

// Restore replaces the state with a snapshot. A built-in quota that SetQuota
// replaced comes back unless the snapshot replaces it too, and an applied value
// for a quota this build does not have is dropped.
func (m *Mock) Restore(_ context.Context, seg snapshot.Segment) error {
	var snap sqSnapshot
	if len(seg.State) > 0 {
		if err := json.Unmarshal(seg.State, &snap); err != nil {
			return fmt.Errorf("servicequotas: restore: %w", err)
		}
	}

	for k := range snap.Applied {
		if _, ok := defaultQuota(k); !ok {
			delete(snap.Applied, k)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.custom = orEmpty(snap.Quotas)
	m.applied = orEmpty(snap.Applied)
	m.resources = orEmpty(snap.Resources)
	m.tags = orEmpty(snap.Tags)
	m.requests = slices.Clone(snap.Requests)
	m.templateOn = snap.TemplateOn
	m.templateRequests = orEmpty(snap.TemplateRequests)
	m.reviewDelay = snap.ReviewDelay

	return nil
}

func orEmpty[V any](in map[string]V) map[string]V {
	if in == nil {
		return map[string]V{}
	}

	return in
}
