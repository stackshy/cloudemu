package resourceexplorer2

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	maxQueryLen      = 1280
	maxSearchViewLen = 1000
	// maxResults is both the largest page and the most resources a Search counts.
	maxResults = 1000
)

// searchScope is what a search covers: the view it runs through and the
// Regions the index holds.
type searchScope struct {
	viewARN  string
	filter   *query
	withTags bool
	// at is the time of the search; it dates resources that carry no creation
	// time.
	at time.Time
	// covers reports whether the index holds resources of a Region.
	covers func(region string) bool
}

// hit is a matching resource and how many keywords it matched.
type hit struct {
	driver.Resource
	score int
}

// position orders hits best match first, then by ARN.
func (h hit) position() []string { //nolint:gocritic // paginate hands over values
	return []string{pagination.IntPosition(int64(-h.score)), h.ARN}
}

// Search returns the resources that match both the view and the query, best
// match first. At most 1,000 resources are returned over all pages.
func (m *Mock) Search(ctx context.Context, in driver.SearchInput) (*driver.SearchOutput, error) {
	if in.QueryString == nil {
		return nil, invalid("QueryString is required")
	}

	if utf8.RuneCountInString(*in.QueryString) > maxQueryLen {
		return nil, invalid("QueryString must be at most %d characters", maxQueryLen)
	}

	q, err := parseQuery(*in.QueryString)
	if err != nil {
		return nil, err
	}

	hits, scope, err := m.find(ctx, q, in.ViewARN)
	if err != nil {
		return nil, err
	}

	complete := len(hits) <= maxResults
	if !complete {
		hits = hits[:maxResults]
	}

	page, next, err := paginate(hits, hit.position, in.Page, maxResults)
	if err != nil {
		return nil, err
	}

	return &driver.SearchOutput{
		Resources: resources(page), Total: len(hits), Complete: complete, ViewARN: scope.viewARN, NextToken: next,
	}, nil
}

// ListResources returns the resources that match both the view and a filter
// string, which cannot hold free-form text.
func (m *Mock) ListResources(ctx context.Context, in driver.ListResourcesInput) (*driver.SearchOutput, error) {
	q, err := parseFilterString(in.FilterString)
	if err != nil {
		return nil, err
	}

	hits, scope, err := m.find(ctx, q, in.ViewARN)
	if err != nil {
		return nil, err
	}

	page, next, err := paginate(hits, hit.position, in.Page, maxResults)
	if err != nil {
		return nil, err
	}

	// AWS documents that no token is generated when MaxResults is 1000.
	if in.MaxResults != nil && *in.MaxResults == maxResults {
		next = ""
	}

	return &driver.SearchOutput{
		Resources: resources(page), Total: len(hits), Complete: true, ViewARN: scope.viewARN, NextToken: next,
	}, nil
}

func resources(hits []hit) []driver.Resource {
	out := make([]driver.Resource, len(hits))
	for i := range hits {
		out[i] = hits[i].Resource
	}

	return out
}

// scope resolves the view and index a search uses. Without a view, and without
// a default one, a search is unfiltered and includes tags; AWS would refuse it.
func (m *Mock) scope(viewARN string) (*searchScope, error) {
	if len(viewARN) > maxSearchViewLen {
		return nil, invalid("ViewArn must be at most %d characters", maxSearchViewLen)
	}

	m.reg.mu.RLock()
	defer m.reg.mu.RUnlock()

	st := m.state()
	out := &searchScope{viewARN: viewARN, filter: &query{}, withTags: true}

	if out.viewARN == "" {
		out.viewARN = st.DefaultView
	}

	if out.viewARN != "" {
		v, err := m.view(out.viewARN)
		if err != nil {
			return nil, err
		}

		if out.filter, err = parseFilterString(v.QueryString); err != nil {
			return nil, err
		}

		out.withTags = slices.Contains(v.Included, driver.PropertyTags)
	}

	if st.Index == nil {
		return nil, cerrors.NewReasonf(cerrors.PermissionDenied, driver.ReasonNoIndex,
			"Resource Explorer is turned off in Region %s: it has no index", m.region)
	}

	out.at = m.now()
	out.covers = m.coverage(st.Index)

	return out, nil
}

// coverage returns which Regions idx holds. The caller holds the lock.
func (m *Mock) coverage(idx *indexRecord) func(region string) bool {
	if !idx.Implicit && idx.Type == driver.IndexTypeLocal {
		return func(region string) bool { return region == idx.Region }
	}

	// Leave out Regions whose index was deleted.
	off := map[string]bool{}

	for name, st := range m.reg.regions {
		if st.Index == nil {
			off[name] = true
		}
	}

	return func(region string) bool { return !off[region] }
}

// inventories returns the inventory of each covered region that has a mock, so
// a search reads the regions its index holds, whoever calls it.
func (r *Registry) inventories(covers func(region string) bool) []Inventory {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []Inventory

	for _, name := range slices.Sorted(maps.Keys(r.attached)) {
		if inv := r.attached[name].inventory; inv != nil && covers(name) {
			out = append(out, inv)
		}
	}

	return out
}

// find returns every resource matching the view and q in the regions the index
// covers, best match first.
func (m *Mock) find(ctx context.Context, q *query, viewARN string) ([]hit, *searchScope, error) {
	scope, err := m.scope(viewARN)
	if err != nil {
		return nil, nil, err
	}

	if q.usesTags && !scope.withTags {
		return nil, nil, invalid("the query filters on tags, but the view does not include the tags property: %s", scope.viewARN)
	}

	// With tags in view, AWS reads a filter that is not valid as free text,
	// unless the query also has a tag filter.
	if q.malformed != nil && (!scope.withTags || q.hasTagFilter) {
		return nil, nil, q.malformed
	}

	var found []resourcediscovery.Resource

	for _, inv := range m.reg.inventories(scope.covers) {
		rows, err := inv.List(ctx, resourcediscovery.Query{})
		if err != nil {
			return nil, nil, err
		}

		found = append(found, rows...)
	}

	return m.rank(found, scope, q), scope, nil
}

// rank returns the inventory rows that match the scope and q, best match first.
func (m *Mock) rank(found []resourcediscovery.Resource, scope *searchScope, q *query) []hit {
	// Global resources are listed once by every live Region.
	seen := make(map[string]bool, len(found))

	var hits []hit

	for i := range found {
		res := m.resource(&found[i], scope.at)
		if seen[res.ARN] || (res.Region != regionGlobal && !scope.covers(res.Region)) {
			continue
		}

		seen[res.ARN] = true

		if score, ok := scope.match(&res, q); ok {
			if !scope.withTags {
				res.Tags = nil
			}

			hits = append(hits, hit{Resource: res, score: score})
		}
	}

	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.ARN, b.ARN))
	})

	return hits
}

// match reports whether res satisfies both the view and q. The view's own
// filter sees tags even when the view hides them from the caller.
func (s *searchScope) match(res *driver.Resource, q *query) (score int, ok bool) {
	d := newDocument(res)
	if _, ok := s.filter.match(d); !ok {
		return 0, false
	}

	if !s.withTags {
		d.text = d.text[:untaggedFields]
	}

	return q.match(d)
}

// untaggedFields is how many leading entries of document.text are not tags.
const untaggedFields = 5

func newDocument(res *driver.Resource) *document {
	d := &document{
		account:      strings.ToLower(res.OwningAccountID),
		arn:          strings.ToLower(res.ARN),
		region:       strings.ToLower(res.Region),
		service:      strings.ToLower(res.Service),
		resourceType: strings.ToLower(res.ResourceType),
		taggable:     res.ResourceType != typeIAMGroup,
		tags:         make(map[string]string, len(res.Tags)),
	}
	d.text = []string{d.arn, d.resourceType, d.service, d.region, d.account}

	for k, v := range res.Tags {
		k, v = strings.ToLower(k), strings.ToLower(v)
		d.tags[k] = v
		d.text = append(d.text, k, v)
	}

	return d
}

// resource converts an inventory row to the form Resource Explorer reports.
func (m *Mock) resource(r *resourcediscovery.Resource, at time.Time) driver.Resource {
	service, resourceType := awsType(r)
	out := driver.Resource{
		ARN: r.ARN, OwningAccountID: m.accountID, Region: r.Region,
		Service: service, ResourceType: resourceType,
		LastReportedAt: r.CreatedAt, Tags: maps.Clone(r.Tags),
	}

	// The inventory carries a hosted zone's bare ID.
	if service == serviceRoute53 && !strings.HasPrefix(out.ARN, "arn:") {
		out.ARN = "arn:aws:route53:::hostedzone/" + strings.TrimPrefix(out.ARN, "/hostedzone/")
	}

	if out.LastReportedAt.IsZero() {
		out.LastReportedAt = at
	}

	if isGlobalService(service) {
		out.Region = regionGlobal
	}

	// AWS does not index tags on IAM resources.
	if service == serviceIAM {
		out.Tags = nil
	}

	return out
}
