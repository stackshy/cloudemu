// Package resourceexplorer2 is the in-memory AWS Resource Explorer: indexes,
// views, searches over the inventory of the emulator, and setup tasks that
// cover several regions.
//
// Every region starts with an implicit LOCAL index, so searches work without
// CreateIndex. Until CreateIndex, UpdateIndexType or a setup task takes that
// index over, a search covers every live region. After that the index behaves
// as in AWS: LOCAL covers its own region and global resources, AGGREGATOR
// covers every region that has an index.
package resourceexplorer2

import (
	"context"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	arnService     = "resource-explorer-2"
	maxTokenLen    = 2048
	maxTags        = 50
	maxTagKeyLen   = 128
	maxTagValueLen = 256
)

var (
	_ driver.ResourceExplorer = (*Mock)(nil)
	_ driver.IndexCreator     = (*Mock)(nil)
	_ driver.IndexPager       = (*Mock)(nil)
	_ driver.ViewPager        = (*Mock)(nil)
)

// Inventory lists the resources of one region.
type Inventory interface {
	List(ctx context.Context, q resourcediscovery.Query) ([]resourcediscovery.Resource, error)
}

// Registry is the Resource Explorer state of an account in every region. An
// index is visible from all regions (ListIndexes, the one aggregator), so the
// regions' mocks share one Registry.
type Registry struct {
	mu      sync.RWMutex
	regions map[string]*regionState
	tasks   map[string]*setupTask
	// attached holds the mock of each region that has one. It saves the region.
	attached map[string]*Mock
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry {
	return &Registry{regions: map[string]*regionState{}, tasks: map[string]*setupTask{}, attached: map[string]*Mock{}}
}

// regionState is the index and the views of one region. It outlives its index,
// so a deleted index is not mistaken for a region nothing touched.
type regionState struct {
	Index       *indexRecord           `json:"index,omitempty"`
	Views       map[string]*viewRecord `json:"views,omitempty"` // keyed by view ARN
	DefaultView string                 `json:"defaultView,omitempty"`

	// savedBy is the region whose snapshot holds this state while the region
	// itself has no mock: the one whose setup task touched it.
	savedBy string
}

func newRegionState() *regionState { return &regionState{Views: map[string]*viewRecord{}} }

// Mock is Resource Explorer as seen from one region.
type Mock struct {
	opts      *config.Options
	accountID string
	region    string
	reg       *Registry
	inventory Inventory // guarded by reg.mu
}

// New returns the Resource Explorer of opts' region in an account of its own,
// with its LOCAL index already made: real Resource Explorer needs an index
// before Search works, and SDK clients expect one without calling CreateIndex.
func New(opts *config.Options) *Mock { return NewInRegistry(opts, NewRegistry()) }

// NewInRegistry is New for a region of the account whose state reg holds.
func NewInRegistry(opts *config.Options, reg *Registry) *Mock {
	m := &Mock{opts: opts, accountID: opts.AccountID, region: opts.Region, reg: reg}

	reg.mu.Lock()
	defer reg.mu.Unlock()

	reg.attached[m.region] = m
	m.ensureIndex()

	return m
}

// Registry returns the state m shares with the mocks of the other regions.
func (m *Mock) Registry() *Registry { return m.reg }

// SetInventory sets the resources of the region that searches find. A search
// from any region of the account reads it.
func (m *Mock) SetInventory(inv Inventory) {
	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	m.inventory = inv
}

func (m *Mock) now() time.Time { return m.opts.Clock.Now().UTC() }

// ensureIndex gives the region its implicit index unless the account already
// knows the region. The caller holds the write lock.
func (m *Mock) ensureIndex() {
	if _, known := m.reg.regions[m.region]; known {
		return
	}

	rec := m.newIndex(m.region)
	rec.Implicit = true
	m.touch(m.region).Index = rec
}

// touch returns the state of region, creating it. While region has no mock, the
// snapshot of m saves it. The caller holds the write lock.
func (m *Mock) touch(region string) *regionState {
	st, ok := m.reg.regions[region]
	if !ok {
		st = newRegionState()
		st.savedBy = m.region
		m.reg.regions[region] = st
	}

	return st
}

// clear removes the index, the views and the default view of region. The caller
// holds the write lock.
func (m *Mock) clear(region string) {
	st := newRegionState()
	st.savedBy = m.touch(region).savedBy
	m.reg.regions[region] = st
}

// state returns the state of the region for reading. The caller holds the lock.
func (m *Mock) state() *regionState {
	if st, ok := m.reg.regions[m.region]; ok {
		return st
	}

	return &regionState{}
}

// begin marks rec as passing through state when async settling is on.
func (m *Mock) begin(rec *indexRecord, state string) {
	rec.Pending, rec.ReadyAt = "", time.Time{}

	if d := m.opts.SettleDuration(settle.DefaultResourceIndexSettle); d > 0 {
		rec.Pending, rec.ReadyAt = state, m.now().Add(d)
	}
}

func invalid(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

func validateTags(tags map[string]string) error {
	if len(tags) > maxTags {
		return invalid("a resource can have at most %d tags", maxTags)
	}

	for k, v := range tags {
		if k == "" || utf8.RuneCountInString(k) > maxTagKeyLen {
			return invalid("tag keys must be 1 to %d characters", maxTagKeyLen)
		}

		if utf8.RuneCountInString(v) > maxTagValueLen {
			return invalid("tag values must be at most %d characters", maxTagValueLen)
		}
	}

	return nil
}

// checkARN refuses an ARN of a length no index or view has. param is the
// request parameter that holds it.
func checkARN(param, arn string) error {
	if arn == "" || len(arn) > maxARNLen {
		return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonARNLength, "%s must be 1 to %d characters", param, maxARNLen)
	}

	return nil
}

// checkLen refuses a string that is set but empty or longer than limit.
func checkLen(param string, v *string, limit int) error {
	if v != nil && (*v == "" || len(*v) > limit) {
		return invalid("%s must be 1 to %d characters", param, limit)
	}

	return nil
}

// paginate returns one page of items in the order of their positions, which pos
// returns. A page starts after the last item of the one before, so an item that
// was deleted in between does not shift the rest. It sorts items in place. limit
// is both the largest MaxResults the operation accepts and its default.
func paginate[T any](
	items []T, pos func(T) []string, page driver.Page, limit int32,
) (out []T, nextToken string, err error) {
	size := limit

	if page.MaxResults != nil {
		size = *page.MaxResults
		if size < 1 || size > limit {
			return nil, "", invalid("MaxResults must be between 1 and %d", limit)
		}
	}

	if len(page.NextToken) > maxTokenLen {
		return nil, "", invalid("NextToken must be at most %d characters", maxTokenLen)
	}

	out, nextToken, err = pagination.SortedPage(items, pos, pagination.Ascending, page.NextToken, int(size))
	if err != nil {
		return nil, "", invalid("NextToken is not valid")
	}

	return out, nextToken, nil
}

// byName is the position of an item that is its own name.
func byName(name string) []string { return []string{name} }

// clonePtr returns a pointer to a copy of v.
func clonePtr[T interface{ Clone() T }](v T) *T {
	c := v.Clone()

	return &c
}
