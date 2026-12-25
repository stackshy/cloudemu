// Package resourceexplorer2 holds the AWS Resource Explorer views, indexes
// and default view of one region. The wire handler serves them and runs
// searches against the resource discovery engine.
package resourceexplorer2

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

// IndexTypeLocal is the type of an index that catalogs only its own region.
const IndexTypeLocal = "LOCAL"

const (
	arnService     = "resource-explorer-2"
	maxTags        = 50
	maxTagKeyLen   = 128
	maxTagValueLen = 256
)

// viewNamePattern is the documented CreateView ViewName constraint.
var viewNamePattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,64}$`)

// View is a saved search filter.
type View struct {
	ARN         string            `json:"arn"`
	Name        string            `json:"name"`
	QueryString string            `json:"queryString,omitempty"`
	Included    []string          `json:"included,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

// Index is a region's resource catalog.
type Index struct {
	ARN       string            `json:"arn"`
	Region    string            `json:"region"`
	Type      string            `json:"type"`
	Tags      map[string]string `json:"tags,omitempty"`
	CreatedAt time.Time         `json:"createdAt"`
}

// Mock is the in-memory Resource Explorer state of one region.
//
//cloudemu:nointercept H1-def-driverless-providers: no driver interface
type Mock struct {
	mu        sync.RWMutex
	clock     config.Clock
	accountID string
	region    string

	views       map[string]*View  // keyed by view ARN
	indexes     map[string]*Index // keyed by region
	defaultView string            // view ARN, empty when none
}

// New returns the state of opts' region with its LOCAL index already made:
// real Resource Explorer needs an index before Search works, and SDK clients
// expect one without calling CreateIndex.
func New(opts *config.Options) *Mock {
	m := &Mock{clock: opts.Clock, accountID: opts.AccountID, region: opts.Region}
	m.reset()

	return m
}

func (m *Mock) reset() {
	m.views = map[string]*View{}
	m.indexes = map[string]*Index{}
	m.defaultView = ""
	m.indexes[m.region] = m.newIndex()
}

func (m *Mock) newIndex() *Index {
	return &Index{
		ARN:    idgen.AWSARN(arnService, m.region, m.accountID, "index/"+idgen.UUID()),
		Region: m.region, Type: IndexTypeLocal, CreatedAt: m.clock.Now().UTC(),
	}
}

// CreateView saves a view. View names are unique in the region.
func (m *Mock) CreateView(name, query string, included []string, tags map[string]string) (*View, error) {
	if err := validateTags(tags); err != nil {
		return nil, err
	}

	if !viewNamePattern.MatchString(name) {
		return nil, cerrors.New(cerrors.InvalidArgument, "ViewName must match [a-zA-Z0-9-]{1,64}")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for _, v := range m.views {
		if v.Name == name {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "view already exists: %s", name)
		}
	}

	now := m.clock.Now().UTC()
	v := &View{
		ARN:  idgen.AWSARN(arnService, m.region, m.accountID, "view/"+name+"/"+idgen.UUID()),
		Name: name, QueryString: query, Included: slices.Clone(included), Tags: copyTags(tags),
		CreatedAt: now, UpdatedAt: now,
	}
	m.views[v.ARN] = v

	return v.clone(), nil
}

// GetView returns a copy of the view with the given ARN.
func (m *Mock) GetView(arn string) (*View, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	v, ok := m.views[arn]
	if !ok {
		return nil, viewNotFound(arn)
	}

	return v.clone(), nil
}

// ListViews returns the ARNs of every view, sorted.
func (m *Mock) ListViews() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return slices.Sorted(maps.Keys(m.views))
}

// UpdateView replaces the view's filter and included properties when given.
func (m *Mock) UpdateView(arn string, query *string, included *[]string) (*View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	v, ok := m.views[arn]
	if !ok {
		return nil, viewNotFound(arn)
	}

	if query != nil {
		v.QueryString = *query
	}

	if included != nil {
		v.Included = slices.Clone(*included)
	}

	v.UpdatedAt = m.clock.Now().UTC()

	return v.clone(), nil
}

// DeleteView removes a view. Deleting the default view leaves the region
// without one until AssociateDefaultView is called again.
func (m *Mock) DeleteView(arn string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.views[arn]; !ok {
		return viewNotFound(arn)
	}

	m.deleteViewLocked(arn)

	return nil
}

func (m *Mock) deleteViewLocked(arn string) {
	delete(m.views, arn)

	if m.defaultView == arn {
		m.defaultView = ""
	}
}

// Indexes returns a copy of every index.
func (m *Mock) Indexes() []Index {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]Index, 0, len(m.indexes))
	for _, r := range slices.Sorted(maps.Keys(m.indexes)) {
		out = append(out, *m.indexes[r].clone())
	}

	return out
}

// GetIndex returns the index of the region.
func (m *Mock) GetIndex() (*Index, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	idx, ok := m.indexes[m.region]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "no index in region: %s", m.region)
	}

	return idx.clone(), nil
}

// CreateIndex returns the region's index, making it when it is missing, and
// sets its tags when given.
func (m *Mock) CreateIndex(tags map[string]string) (*Index, error) {
	if err := validateTags(tags); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	idx, ok := m.indexes[m.region]
	if !ok {
		idx = m.newIndex()
		m.indexes[m.region] = idx
	}

	if len(tags) > 0 {
		idx.Tags = copyTags(tags)
	}

	return idx.clone(), nil
}

// DeleteIndex removes the index with the given ARN and, as in AWS, every view
// of its region. It returns the removed index and the time of the change.
func (m *Mock) DeleteIndex(arn string) (*Index, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for region, idx := range m.indexes {
		if idx.ARN != arn {
			continue
		}

		delete(m.indexes, region)

		marker := ":" + region + ":"
		for viewARN := range m.views {
			if strings.Contains(viewARN, marker) {
				m.deleteViewLocked(viewARN)
			}
		}

		return idx.clone(), m.clock.Now().UTC(), nil
	}

	return nil, time.Time{}, cerrors.Newf(cerrors.NotFound, "index not found: %s", arn)
}

// DefaultView returns the default view's ARN, or "" when there is none.
func (m *Mock) DefaultView() string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.defaultView
}

// AssociateDefaultView makes an existing view the region's default.
func (m *Mock) AssociateDefaultView(arn string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.views[arn]; !ok {
		return viewNotFound(arn)
	}

	m.defaultView = arn

	return nil
}

// DisassociateDefaultView clears the region's default view.
func (m *Mock) DisassociateDefaultView() {
	m.mu.Lock()
	m.defaultView = ""
	m.mu.Unlock()
}

// Tags returns a copy of the tags of the view or index with the given ARN.
func (m *Mock) Tags(arn string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	tags, _, err := m.tagOwner(arn)
	if err != nil {
		return nil, err
	}

	return copyTags(tags), nil
}

// TagResource merges tags onto a view or index.
func (m *Mock) TagResource(arn string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, set, err := m.tagOwner(arn)
	if err != nil {
		return err
	}

	merged := copyTags(cur)
	if merged == nil {
		merged = map[string]string{}
	}

	maps.Copy(merged, tags)

	if err := validateTags(merged); err != nil {
		return err
	}

	set(merged)

	return nil
}

// UntagResource removes tag keys from a view or index.
func (m *Mock) UntagResource(arn string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, set, err := m.tagOwner(arn)
	if err != nil {
		return err
	}

	merged := copyTags(cur)
	for _, k := range keys {
		delete(merged, k)
	}

	set(merged)

	return nil
}

// tagOwner returns the tags of the view or index with the given ARN and a
// function that replaces them. The caller holds m.mu.
func (m *Mock) tagOwner(arn string) (tags map[string]string, set func(map[string]string), err error) {
	if v, ok := m.views[arn]; ok {
		return v.Tags, func(t map[string]string) { v.Tags = t }, nil
	}

	for _, idx := range m.indexes {
		if idx.ARN == arn {
			return idx.Tags, func(t map[string]string) { idx.Tags = t }, nil
		}
	}

	return nil, nil, cerrors.Newf(cerrors.NotFound, "resource not found: %s", arn)
}

func validateTags(tags map[string]string) error {
	if len(tags) > maxTags {
		return cerrors.New(cerrors.InvalidArgument, "a resource can have at most 50 tags")
	}

	for k, v := range tags {
		if k == "" || len(k) > maxTagKeyLen {
			return cerrors.New(cerrors.InvalidArgument, "tag keys must be 1 to 128 characters")
		}

		if len(v) > maxTagValueLen {
			return cerrors.New(cerrors.InvalidArgument, "tag values must be at most 256 characters")
		}
	}

	return nil
}

func viewNotFound(arn string) error {
	return cerrors.Newf(cerrors.NotFound, "view not found: %s", arn)
}

func copyTags(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	return maps.Clone(m)
}

func (v *View) clone() *View {
	out := *v
	out.Included = slices.Clone(v.Included)
	out.Tags = copyTags(v.Tags)

	return &out
}

func (i *Index) clone() *Index {
	out := *i
	out.Tags = copyTags(i.Tags)

	return &out
}
