package resourceexplorer2

import (
	"context"
	"maps"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	maxIndexPage       = 100
	maxMemberIndexPage = 10
	maxMemberAccounts  = 10
	maxIndexRegions    = 20
)

// indexRecord is a stored index. It leaves State, ReplicatingFrom and
// ReplicatingTo empty, and UpdatedAt until its type changes: observe fills
// them in.
type indexRecord struct {
	driver.Index
	// Implicit marks the index a region starts with.
	Implicit    bool   `json:"implicit,omitempty"`
	ClientToken string `json:"clientToken,omitempty"`
	// RequestTags are the tags of the CreateIndex call, to recognize a retry.
	RequestTags map[string]string `json:"requestTags,omitempty"`
	// Pending is the state reported until ReadyAt.
	Pending string    `json:"pending,omitempty"`
	ReadyAt time.Time `json:"readyAt,omitzero"`
}

func (m *Mock) newIndex(region string) *indexRecord {
	return &indexRecord{Index: driver.Index{
		ARN:    idgen.AWSARN(arnService, region, m.accountID, "index/"+idgen.UUID()),
		Region: region, Type: driver.IndexTypeLocal, CreatedAt: m.now(),
	}}
}

// CreateIndex creates the region's index: CreateIndexWithOptions without a
// client token.
func (m *Mock) CreateIndex(_ context.Context, tags map[string]string) (*driver.Index, error) {
	return m.createIndex(driver.CreateIndexInput{Tags: tags})
}

// CreateIndexWithOptions creates the region's index. The first call takes over
// the implicit index; after that a call is a conflict, unless it repeats the
// client token and the tags of the one that created the index.
func (m *Mock) CreateIndexWithOptions(_ context.Context, in driver.CreateIndexInput) (*driver.Index, error) {
	return m.createIndex(in)
}

func (m *Mock) createIndex(in driver.CreateIndexInput) (*driver.Index, error) {
	if err := validateTags(in.Tags); err != nil {
		return nil, err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	if cur := m.touch(m.region).Index; cur != nil && !cur.Implicit {
		if in.ClientToken == "" || in.ClientToken != cur.ClientToken || !maps.Equal(in.Tags, cur.RequestTags) {
			return nil, cerrors.Newf(cerrors.AlreadyExists, "an index already exists in Region %s: %s", m.region, cur.ARN)
		}

		return m.observe(cur), nil
	}

	rec := m.installIndex(m.region)
	rec.ClientToken = in.ClientToken
	rec.RequestTags = copyTags(in.Tags)

	if len(in.Tags) > 0 {
		rec.Tags = copyTags(in.Tags)
	}

	out := m.observe(rec)
	out.State = driver.IndexStateCreating

	return out, nil
}

// installIndex puts an explicit index in region, keeping the ARN and tags of an
// implicit one. The caller holds the write lock and has checked that no
// explicit index exists.
func (m *Mock) installIndex(region string) *indexRecord {
	st := m.touch(region)
	rec := m.newIndex(region)

	if st.Index != nil {
		rec.ARN = st.Index.ARN
		rec.Tags = st.Index.Tags
	}

	m.begin(rec, driver.IndexStateCreating)
	st.Index = rec

	return rec
}

// GetIndex returns the index of the region.
func (m *Mock) GetIndex(_ context.Context) (*driver.Index, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	rec := m.state().Index
	if rec == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "no index in region: %s", m.region)
	}

	return m.observe(rec), nil
}

// DeleteIndex removes the index of the region and, as in AWS, every view of
// the region. It returns the removed index and the time of the change.
func (m *Mock) DeleteIndex(_ context.Context, arn string) (*driver.Index, time.Time, error) {
	if err := checkARN("Arn", arn); err != nil {
		return nil, time.Time{}, err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	rec, err := m.ownIndex(arn)
	if err != nil {
		return nil, time.Time{}, err
	}

	out := m.observe(rec)
	out.State = driver.IndexStateDeleting
	out.UpdatedAt = m.now()

	m.clear(m.region)

	return out, out.UpdatedAt, nil
}

// ownIndex returns the region's index when arn names it. The caller holds the lock.
func (m *Mock) ownIndex(arn string) (*indexRecord, error) {
	if rec := m.state().Index; rec != nil && rec.ARN == arn {
		return rec, nil
	}

	return nil, cerrors.Newf(cerrors.NotFound, "index not found: %s", arn)
}

func checkIndexType(t string) error {
	if t != driver.IndexTypeLocal && t != driver.IndexTypeAggregator {
		return invalid("Type must be %s or %s", driver.IndexTypeLocal, driver.IndexTypeAggregator)
	}

	return nil
}

// UpdateIndexType promotes the region's index to AGGREGATOR or demotes it to
// LOCAL. An account has at most one aggregator.
func (m *Mock) UpdateIndexType(_ context.Context, arn, indexType string) (*driver.Index, error) {
	if err := checkARN("Arn", arn); err != nil {
		return nil, err
	}

	if err := checkIndexType(indexType); err != nil {
		return nil, err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	rec, err := m.ownIndex(arn)
	if err != nil {
		return nil, err
	}

	if indexType == driver.IndexTypeAggregator {
		if err := m.reg.checkAggregator(m.region); err != nil {
			return nil, err
		}
	}

	rec.Implicit = false

	if rec.Type == indexType {
		return m.observe(rec), nil
	}

	m.setType(rec, indexType)

	out := m.observe(rec)
	out.State = driver.IndexStateUpdating

	return out, nil
}

func (m *Mock) setType(rec *indexRecord, indexType string) {
	rec.Type = indexType
	rec.UpdatedAt = m.now()
	m.begin(rec, driver.IndexStateUpdating)
}

// aggregator returns the region of the account's aggregator index, or "". The
// caller holds the lock.
func (r *Registry) aggregator() string {
	for name, st := range r.regions {
		if st.Index != nil && st.Index.Type == driver.IndexTypeAggregator {
			return name
		}
	}

	return ""
}

// checkAggregator refuses region as the aggregator when another one is. The
// caller holds the lock.
func (r *Registry) checkAggregator(region string) error {
	if cur := r.aggregator(); cur != "" && cur != region {
		return cerrors.Newf(cerrors.AlreadyExists, "the account already has an aggregator index in Region %s", cur)
	}

	return nil
}

// indexedRegions returns the sorted regions that have an index. The caller
// holds the lock.
func (r *Registry) indexedRegions() []string {
	out := make([]string, 0, len(r.regions))

	for name, st := range r.regions {
		if st.Index != nil {
			out = append(out, name)
		}
	}

	slices.Sort(out)

	return out
}

// observe returns a copy of rec as callers see it now. The caller holds the lock.
func (m *Mock) observe(rec *indexRecord) *driver.Index {
	out := clonePtr(rec.Index)
	out.State = driver.IndexStateActive

	if rec.Pending != "" && m.now().Before(rec.ReadyAt) {
		out.State = rec.Pending
	}

	if out.UpdatedAt.IsZero() {
		out.UpdatedAt = out.CreatedAt
	}

	if rec.Type == driver.IndexTypeAggregator {
		out.ReplicatingFrom = slices.DeleteFunc(m.reg.indexedRegions(), func(r string) bool { return r == rec.Region })
	} else if agg := m.reg.aggregator(); agg != "" {
		out.ReplicatingTo = []string{agg}
	}

	return out
}

// ListIndexes returns the account's indexes in every region.
func (m *Mock) ListIndexes(_ context.Context) ([]driver.Index, error) {
	return m.indexes(nil, ""), nil
}

// ListIndexesPage returns one page of the account's indexes, of some regions or
// of one type.
func (m *Mock) ListIndexesPage(
	_ context.Context, in driver.ListIndexesInput,
) (indexes []driver.Index, nextToken string, err error) {
	return m.indexPage(&in)
}

func (m *Mock) indexPage(in *driver.ListIndexesInput) (indexes []driver.Index, nextToken string, err error) {
	if in.Type != "" {
		if err := checkIndexType(in.Type); err != nil {
			return nil, "", err
		}
	}

	if len(in.Regions) > maxIndexRegions {
		return nil, "", invalid("Regions can have at most %d items", maxIndexRegions)
	}

	return paginate(m.indexes(in.Regions, in.Type), byRegion, in.Page, maxIndexPage)
}

// byRegion is the position of an index in a list.
func byRegion(idx driver.Index) []string { return []string{idx.Region} } //nolint:gocritic // paginate hands over values

// indexes returns the indexes in regions of type typ. No regions and an empty
// type take every one.
func (m *Mock) indexes(regions []string, typ string) []driver.Index {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	names := m.reg.indexedRegions()
	out := make([]driver.Index, 0, len(names))

	for _, name := range names {
		rec := m.reg.regions[name].Index

		if (typ == "" || typ == rec.Type) && (len(regions) == 0 || slices.Contains(regions, name)) {
			out = append(out, *m.observe(rec))
		}
	}

	return out
}

// ListIndexesForMembers needs an organization with trusted access to Resource
// Explorer. The emulated account has none (see
// GetAccountLevelServiceConfiguration), so valid requests are denied.
func (*Mock) ListIndexesForMembers(
	_ context.Context, in driver.ListMemberIndexesInput,
) (indexes []driver.Index, nextToken string, err error) {
	if len(in.AccountIDs) == 0 || len(in.AccountIDs) > maxMemberAccounts {
		return nil, "", invalid("AccountIdList must have 1 to %d items", maxMemberAccounts)
	}

	if _, _, err := paginate(nil, byRegion, in.Page, maxMemberIndexPage); err != nil {
		return nil, "", err
	}

	return nil, "", cerrors.NewReason(cerrors.PermissionDenied, driver.ReasonNotAdministrator,
		"only the management account or a delegated administrator with service access enabled can list the indexes of member accounts")
}
