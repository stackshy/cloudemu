package resourceexplorer2

import (
	"context"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	maxIndexPage       = 100
	maxMemberIndexPage = 10
	maxMemberAccounts  = 10
	maxIndexRegions    = 20
)

// CreateIndex creates the Region's index. The first call takes over the
// implicit index; after that a second call is a conflict, unless it repeats the
// original request's ClientToken and tags.
func (m *Mock) CreateIndex(_ context.Context, in driver.CreateIndexInput) (*driver.Index, error) {
	if err := validateTags(in.Tags); err != nil {
		return nil, err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	st := m.reg.region(m.opts.Region)

	if cur := st.Index; cur != nil && !cur.Implicit {
		if in.ClientToken == "" || in.ClientToken != cur.ClientToken || !maps.Equal(in.Tags, cur.RequestTags) {
			return nil, conflict("an index already exists in Region %s: %s", m.opts.Region, cur.ARN)
		}

		out := m.viewIndex(cur)

		return &out, nil
	}

	rec := m.createIndex(m.opts.Region)
	rec.ClientToken = in.ClientToken
	rec.RequestTags = maps.Clone(in.Tags)

	if len(in.Tags) > 0 {
		rec.Tags = maps.Clone(in.Tags)
	}

	out := m.viewIndex(rec)
	out.State = driver.IndexStateCreating

	return &out, nil
}

// createIndex installs an explicit index in region, keeping the ARN and tags of
// an implicit one. The caller holds the write lock and has checked that no
// explicit index exists.
func (m *Mock) createIndex(region string) *indexRecord {
	st := m.reg.region(region)
	rec := m.newIndex(region)

	if st.Index != nil {
		rec.ARN = st.Index.ARN
		rec.Tags = st.Index.Tags
	}

	m.begin(rec, driver.IndexStateCreating)
	st.Index = rec

	return rec
}

// GetIndex returns the Region's index.
func (m *Mock) GetIndex(_ context.Context) (*driver.Index, error) {
	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	rec := m.state().Index
	if rec == nil {
		return nil, notFound("no index exists in Region %s", m.opts.Region)
	}

	out := m.viewIndex(rec)

	return &out, nil
}

// DeleteIndex removes the Region's index and every view in the Region.
func (m *Mock) DeleteIndex(_ context.Context, arn string) (*driver.Index, error) {
	if err := validateARN("Arn", arn); err != nil {
		return nil, err
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	rec, err := m.ownIndex(arn)
	if err != nil {
		return nil, err
	}

	out := m.viewIndex(rec)
	out.State = driver.IndexStateDeleting
	out.LastUpdatedAt = m.now()

	m.reg.regions[m.opts.Region] = &regionState{Views: map[string]*viewRecord{}}

	return &out, nil
}

// ownIndex returns the Region's index when arn names it. The caller holds the lock.
func (m *Mock) ownIndex(arn string) (*indexRecord, error) {
	if rec := m.state().Index; rec != nil && rec.ARN == arn {
		return rec, nil
	}

	return nil, notFound("index not found: %s", arn)
}

// UpdateIndexType promotes the Region's index to AGGREGATOR or demotes it to
// LOCAL. An account has at most one aggregator.
func (m *Mock) UpdateIndexType(_ context.Context, arn, indexType string) (*driver.Index, error) {
	if err := validateARN("Arn", arn); err != nil {
		return nil, err
	}

	if indexType != driver.IndexTypeLocal && indexType != driver.IndexTypeAggregator {
		return nil, validation("Type must be %s or %s", driver.IndexTypeLocal, driver.IndexTypeAggregator)
	}

	m.reg.mu.Lock()
	defer m.reg.mu.Unlock()

	rec, err := m.ownIndex(arn)
	if err != nil {
		return nil, err
	}

	if indexType == driver.IndexTypeAggregator {
		if other := m.reg.aggregator(); other != "" && other != m.opts.Region {
			return nil, conflict("the account already has an aggregator index in Region %s", other)
		}
	}

	rec.Implicit = false

	if rec.Type == indexType {
		out := m.viewIndex(rec)

		return &out, nil
	}

	m.setType(rec, indexType)

	out := m.viewIndex(rec)
	out.State = driver.IndexStateUpdating

	return &out, nil
}

func (m *Mock) setType(rec *indexRecord, indexType string) {
	rec.Type = indexType
	rec.LastUpdatedAt = m.now()
	m.begin(rec, driver.IndexStateUpdating)
}

// aggregator returns the Region of the account's aggregator index, or "". The
// caller holds the lock.
func (r *Registry) aggregator() string {
	for name, st := range r.regions {
		if st.Index != nil && st.Index.Type == driver.IndexTypeAggregator {
			return name
		}
	}

	return ""
}

// indexedRegions returns the sorted Regions that have an index. The caller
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

// viewIndex returns a copy of rec as callers see it now. The caller holds the lock.
func (m *Mock) viewIndex(rec *indexRecord) driver.Index {
	out := rec.Index
	out.Tags = maps.Clone(rec.Tags)

	if rec.Pending != "" && m.now().Before(rec.ReadyAt) {
		out.State = rec.Pending
	}

	if rec.Type == driver.IndexTypeAggregator {
		out.ReplicatingFrom = slices.DeleteFunc(m.reg.indexedRegions(), func(r string) bool { return r == rec.Region })
	} else if agg := m.reg.aggregator(); agg != "" {
		out.ReplicatingTo = []string{agg}
	}

	return out
}

// ListIndexes lists the account's indexes in every Region.
func (m *Mock) ListIndexes(_ context.Context, in driver.ListIndexesInput) (indexes []driver.Index, nextToken string, err error) {
	if in.Type != "" && in.Type != driver.IndexTypeLocal && in.Type != driver.IndexTypeAggregator {
		return nil, "", validation("Type must be %s or %s", driver.IndexTypeLocal, driver.IndexTypeAggregator)
	}

	if len(in.Regions) > maxIndexRegions {
		return nil, "", validation("Regions can have at most %d items", maxIndexRegions)
	}

	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	var all []driver.Index

	for _, name := range m.reg.indexedRegions() {
		rec := m.reg.regions[name].Index

		if (in.Type == "" || in.Type == rec.Type) && (len(in.Regions) == 0 || slices.Contains(in.Regions, name)) {
			all = append(all, m.viewIndex(rec))
		}
	}

	return paginate(all, in.Page, maxIndexPage)
}

// ListIndexesForMembers needs an organization with trusted access to Resource
// Explorer. The emulated account has none (see
// GetAccountLevelServiceConfiguration), so valid requests are denied.
func (*Mock) ListIndexesForMembers(
	_ context.Context, accountIDs []string, page driver.Page,
) (indexes []driver.Index, nextToken string, err error) {
	if len(accountIDs) == 0 || len(accountIDs) > maxMemberAccounts {
		return nil, "", validation("AccountIdList must have 1 to %d items", maxMemberAccounts)
	}

	if _, _, err := paginate[driver.Index](nil, page, maxMemberIndexPage); err != nil {
		return nil, "", err
	}

	return nil, "", accessDenied("only the management account or a delegated administrator " +
		"with service access enabled can list the indexes of member accounts")
}
