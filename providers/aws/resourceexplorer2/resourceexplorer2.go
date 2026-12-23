// Package resourceexplorer2 is an in-memory implementation of AWS Resource
// Explorer 2: indexes, views, search over the emulator's own inventory, and
// multi-Region setup tasks.
//
// Every Region starts with an implicit LOCAL index, so searches work without
// calling CreateIndex. Until CreateIndex, UpdateIndexType or a setup task takes
// that index over, it is not scoped: a search covers every live Region. After
// that the index behaves as in AWS: LOCAL covers its own Region and global
// resources, AGGREGATOR covers every Region that has an index.
package resourceexplorer2

import (
	"maps"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

var _ driver.ResourceExplorer2 = (*Mock)(nil)

const (
	serviceName = "resource-explorer-2"

	maxARNLen      = 1011
	maxTokenLen    = 2048
	maxTags        = 50
	maxTagKeyLen   = 128
	maxTagValueLen = 256
)

// Registry is the account's Resource Explorer state across every Region. An
// index in one Region is visible from all others (ListIndexes, the single
// aggregator), so the Regions' mocks share one Registry.
type Registry struct {
	mu      sync.RWMutex
	regions map[string]*regionState
	tasks   map[string]*setupTask
	// attached holds the Regions that have a live Mock. Each gets an implicit
	// index when a restored snapshot knows nothing about it.
	attached map[string]*Mock
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{
		regions:  map[string]*regionState{},
		tasks:    map[string]*setupTask{},
		attached: map[string]*Mock{},
	}
}

// regionState is one Region's index and views. It outlives its index, so a
// deleted index is not mistaken for a Region that was never touched.
type regionState struct {
	Index       *indexRecord           `json:"index,omitempty"`
	Views       map[string]*viewRecord `json:"views,omitempty"` // keyed by view ARN
	DefaultView string                 `json:"defaultView,omitempty"`
}

type indexRecord struct {
	driver.Index
	// Implicit marks the index the emulator created on its own.
	Implicit    bool   `json:"implicit,omitempty"`
	ClientToken string `json:"clientToken,omitempty"`
	// RequestTags are the tags CreateIndex was called with, to recognize a retry.
	RequestTags map[string]string `json:"requestTags,omitempty"`
	// Pending is the state reported until ReadyAt.
	Pending string    `json:"pending,omitempty"`
	ReadyAt time.Time `json:"readyAt,omitzero"`
}

type viewRecord struct {
	driver.View
	ClientToken string `json:"clientToken,omitempty"`
	// Request is the view as first created, to recognize a retry.
	Request *driver.View `json:"request,omitempty"`
}

// Mock is Resource Explorer 2 as seen from one Region.
type Mock struct {
	opts      *config.Options
	reg       *Registry
	inventory driver.Inventory
}

// New returns the mock for opts.Region over reg. A nil reg gives the mock its
// own Registry.
func New(opts *config.Options, reg *Registry) *Mock {
	if reg == nil {
		reg = NewRegistry()
	}

	m := &Mock{opts: opts, reg: reg}

	reg.mu.Lock()
	defer reg.mu.Unlock()

	reg.attached[opts.Region] = m
	m.ensureImplicitIndex()

	return m
}

// Registry returns the account state m shares with the other Regions' mocks.
func (m *Mock) Registry() *Registry { return m.reg }

// SetInventory sets the resource catalog searches run over.
func (m *Mock) SetInventory(inv driver.Inventory) { m.inventory = inv }

// WithInventory returns a mock over the same state that searches inv instead.
func (m *Mock) WithInventory(inv driver.Inventory) driver.ResourceExplorer2 {
	c := *m
	c.inventory = inv

	return &c
}

func (m *Mock) now() time.Time { return m.opts.Clock.Now().UTC() }

// ensureImplicitIndex gives the Region its implicit index unless the Registry
// already knows the Region. The caller holds the write lock.
func (m *Mock) ensureImplicitIndex() {
	if _, known := m.reg.regions[m.opts.Region]; known {
		return
	}

	rec := m.newIndex(m.opts.Region)
	rec.Implicit = true
	m.reg.region(m.opts.Region).Index = rec
}

// region returns the Region's state, creating it. The caller holds the write lock.
func (r *Registry) region(name string) *regionState {
	st, ok := r.regions[name]
	if !ok {
		st = &regionState{Views: map[string]*viewRecord{}}
		r.regions[name] = st
	}

	return st
}

// state returns the Region's state for reading, or an empty one.
func (m *Mock) state() *regionState {
	if st, ok := m.reg.regions[m.opts.Region]; ok {
		return st
	}

	return &regionState{}
}

func (m *Mock) newIndex(region string) *indexRecord {
	now := m.now()

	return &indexRecord{Index: driver.Index{
		ARN:       idgen.AWSARN(serviceName, region, m.opts.AccountID, "index/"+idgen.UUID()),
		Region:    region,
		Type:      driver.IndexTypeLocal,
		State:     driver.IndexStateActive,
		CreatedAt: now, LastUpdatedAt: now,
	}}
}

// begin marks rec as passing through state when async settling is on.
func (m *Mock) begin(rec *indexRecord, state string) {
	rec.Pending, rec.ReadyAt = "", time.Time{}

	if d := m.opts.SettleDuration(settle.DefaultResourceIndexSettle); d > 0 {
		rec.Pending, rec.ReadyAt = state, m.now().Add(d)
	}
}

func validateARN(field, arn string) error {
	if arn == "" || len(arn) > maxARNLen {
		return validation("%s must be 1 to %d characters", field, maxARNLen)
	}

	return nil
}

func validateTags(tags map[string]string) error {
	if len(tags) > maxTags {
		return validation("a resource can have at most %d tags", maxTags)
	}

	for k, v := range tags {
		if k == "" || utf8.RuneCountInString(k) > maxTagKeyLen {
			return validation("tag keys must be 1 to %d characters", maxTagKeyLen)
		}

		if utf8.RuneCountInString(v) > maxTagValueLen {
			return validation("tag values must be at most %d characters", maxTagValueLen)
		}
	}

	return nil
}

// paginate returns one page of items, which must be in a stable order. limit is
// both the largest MaxResults the operation accepts and its default.
func paginate[T any](items []T, page driver.Page, limit int32) (out []T, nextToken string, err error) {
	size := limit

	if page.MaxResults != nil {
		size = *page.MaxResults
		if size < 1 || size > limit {
			return nil, "", validation("MaxResults must be between 1 and %d", limit)
		}
	}

	if len(page.NextToken) > maxTokenLen {
		return nil, "", validation("NextToken must be at most %d characters", maxTokenLen)
	}

	p, err := pagination.Paginate(items, page.NextToken, int(size))
	if err != nil {
		return nil, "", validation("NextToken is not valid")
	}

	return p.Items, p.NextPageToken, nil
}

func cloneView(v *driver.View) driver.View {
	c := *v
	c.IncludedProperties = slices.Clone(v.IncludedProperties)
	c.Tags = maps.Clone(v.Tags)

	return c
}
