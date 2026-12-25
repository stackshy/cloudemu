package route53resolver

import (
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

// pageBounds is the documented MaxResults range of a List operation. The
// bounds come from the "Valid Range" of MaxResults on each operation's page in
// the Route 53 Resolver API reference. def is the page size when MaxResults is
// omitted.
type pageBounds struct{ min, max, def int }

// Filter names shared by several operations, in the normalized form
// normalizeFilterName produces.
const (
	fnCreatorRequestID = "creatorrequestid"
	fnName             = "name"
	fnStatus           = "status"
	fnCreationTime     = "creationtime"
	fnID               = "id"
)

//nolint:gochecknoglobals // fixed documented per-operation ranges.
var (
	boundsDefault        = pageBounds{min: 1, max: 100, def: 100}
	boundsResolverConfig = pageBounds{min: 5, max: 100, def: 100}
	boundsDomains        = pageBounds{min: 1, max: 5000, def: 100}
	boundsFirewallConfig = pageBounds{min: 5, max: 10, def: 10}
)

// pageSize checks MaxResults against the operation's bounds and returns the
// page size.
func pageSize(o driver.ListOptions, b pageBounds) (int, error) {
	if o.MaxResults == nil {
		return b.def, nil
	}

	n := int(*o.MaxResults)
	if n < b.min || n > b.max {
		return 0, errors.Newf(errors.InvalidArgument, "MaxResults must be between %d and %d", b.min, b.max)
	}

	return n, nil
}

// paginate applies MaxResults/NextToken to the values of one resource (its
// addresses, domains or tags), already in a stable order. It returns the page
// and the token for the next one ("" when done).
func paginate[T any](items []T, o driver.ListOptions, b pageBounds) (page []T, next string, err error) {
	size, err := pageSize(o, b)
	if err != nil {
		return nil, "", err
	}

	p, perr := pagination.Paginate(items, o.NextToken, size)
	if perr != nil {
		return nil, "", driver.ErrInvalidNextToken()
	}

	return p.Items, p.NextPageToken, nil
}

// listStore pages a store in id order with MaxResults/NextToken: each value
// is viewed (copied with its observed state) and, for a filterable List
// (fields set), kept when it matches every filter. The token is the last id
// of the page, so a resource created or deleted between pages does not shift
// the rest.
func listStore[T any](
	s *memstore.Store[*T], view func(*T) T, o driver.ListOptions, b pageBounds, fields map[string]filterField[T],
) (page []T, next string, err error) {
	keep, err := filterKeep(view, o.Filters, fields)
	if err != nil {
		return nil, "", err
	}

	size, err := pageSize(o, b)
	if err != nil {
		return nil, "", err
	}

	vals, next, err := pagination.StorePage(s, "", o.NextToken, size, keep)
	if err != nil {
		return nil, "", driver.ErrInvalidNextToken()
	}

	for _, v := range vals {
		page = append(page, view(v))
	}

	return page, next, nil
}

// filterKeep checks the filter names and returns the test a listed value
// must pass, nil when there is nothing to filter. fields is nil for a List
// that takes no filters.
func filterKeep[T any](view func(*T) T, filters []driver.Filter, fields map[string]filterField[T]) (func(string, *T) bool, error) {
	if fields == nil {
		return nil, nil
	}

	if err := checkFilterNames(filters, fields); err != nil {
		return nil, err
	}

	if len(filters) == 0 {
		return nil, nil
	}

	return func(_ string, v *T) bool {
		t := view(v)

		return matchesAll(&t, filters, fields)
	}, nil
}

// filterField reads the values a resource exposes for one filter name.
type filterField[T any] func(*T) []string

// normalizeFilterName maps the CamelCase and legacy UPPER_SNAKE spellings of a
// filter name to one key.
func normalizeFilterName(n string) string {
	return strings.ToLower(strings.ReplaceAll(n, "_", ""))
}

// checkFilterNames rejects a filter name the operation does not know.
func checkFilterNames[T any](filters []driver.Filter, fields map[string]filterField[T]) error {
	for _, f := range filters {
		if _, ok := fields[normalizeFilterName(f.Name)]; !ok {
			return errors.Newf(errors.InvalidArgument, "Filter name %q is not valid for this operation", f.Name)
		}
	}

	return nil
}

// applyFilters keeps the items matching every filter: a filter matches when any
// of its values equals any value the field exposes, and filters are ANDed. An
// unknown filter name is rejected.
func applyFilters[T any](items []T, filters []driver.Filter, fields map[string]filterField[T]) ([]T, error) {
	if len(filters) == 0 {
		return items, nil
	}

	if err := checkFilterNames(filters, fields); err != nil {
		return nil, err
	}

	out := make([]T, 0, len(items))

	for i := range items {
		if matchesAll(&items[i], filters, fields) {
			out = append(out, items[i])
		}
	}

	return out, nil
}

func matchesAll[T any](item *T, filters []driver.Filter, fields map[string]filterField[T]) bool {
	for _, f := range filters {
		if len(f.Values) == 0 {
			continue
		}

		if !anyEqual(fields[normalizeFilterName(f.Name)](item), f.Values) {
			return false
		}
	}

	return true
}

func anyEqual(have, want []string) bool {
	for _, h := range have {
		for _, w := range want {
			if h == w {
				return true
			}
		}
	}

	return false
}

func one(s string) []string { return []string{s} }

func itoa32(n int32) []string { return one(strconv.Itoa(int(n))) }

//nolint:gochecknoglobals // fixed filter-name tables.
var (
	endpointFilters = map[string]filterField[driver.ResolverEndpoint]{
		fnCreatorRequestID: func(e *driver.ResolverEndpoint) []string { return one(e.CreatorRequestID) },
		"direction":        func(e *driver.ResolverEndpoint) []string { return one(e.Direction) },
		"hostvpcid":        func(e *driver.ResolverEndpoint) []string { return one(e.HostVPCID) },
		"ipaddresscount":   func(e *driver.ResolverEndpoint) []string { return itoa32(e.IPAddressCount) },
		fnName:             func(e *driver.ResolverEndpoint) []string { return one(e.Name) },
		"securitygroupids": func(e *driver.ResolverEndpoint) []string { return e.SecurityGroupIDs },
		fnStatus:           func(e *driver.ResolverEndpoint) []string { return one(e.Status) },
	}

	ruleFilters = map[string]filterField[driver.ResolverRule]{
		fnCreatorRequestID:   func(r *driver.ResolverRule) []string { return one(r.CreatorRequestID) },
		"domainname":         func(r *driver.ResolverRule) []string { return one(r.DomainName) },
		fnName:               func(r *driver.ResolverRule) []string { return one(r.Name) },
		"resolverendpointid": func(r *driver.ResolverRule) []string { return one(r.ResolverEndpointID) },
		fnStatus:             func(r *driver.ResolverRule) []string { return one(r.Status) },
		"type":               func(r *driver.ResolverRule) []string { return one(r.RuleType) },
		"targetip":           ruleTargetIPs,
	}

	ruleAssocFilters = map[string]filterField[driver.ResolverRuleAssociation]{
		fnName:           func(a *driver.ResolverRuleAssociation) []string { return one(a.Name) },
		"resolverruleid": func(a *driver.ResolverRuleAssociation) []string { return one(a.ResolverRuleID) },
		fnStatus:         func(a *driver.ResolverRuleAssociation) []string { return one(a.Status) },
		"vpcid":          func(a *driver.ResolverRuleAssociation) []string { return one(a.VPCID) },
	}

	qlcFilters = map[string]filterField[driver.QueryLogConfig]{
		"arn":              func(c *driver.QueryLogConfig) []string { return one(c.ARN) },
		"associationcount": func(c *driver.QueryLogConfig) []string { return itoa32(c.AssociationCount) },
		fnCreationTime:     func(c *driver.QueryLogConfig) []string { return one(c.CreatedAt) },
		fnCreatorRequestID: func(c *driver.QueryLogConfig) []string { return one(c.CreatorRequestID) },
		"destination":      func(c *driver.QueryLogConfig) []string { return one(qlcDestinationService(c.DestinationARN)) },
		"destinationarn":   func(c *driver.QueryLogConfig) []string { return one(c.DestinationARN) },
		fnID:               func(c *driver.QueryLogConfig) []string { return one(c.ID) },
		fnName:             func(c *driver.QueryLogConfig) []string { return one(c.Name) },
		"ownerid":          func(c *driver.QueryLogConfig) []string { return one(c.OwnerID) },
		"sharestatus":      func(c *driver.QueryLogConfig) []string { return one(c.ShareStatus) },
		fnStatus:           func(c *driver.QueryLogConfig) []string { return one(c.Status) },
	}

	qlcAssocFilters = map[string]filterField[driver.QueryLogConfigAssociation]{
		fnCreationTime:             func(a *driver.QueryLogConfigAssociation) []string { return one(a.CreatedAt) },
		"error":                    func(a *driver.QueryLogConfigAssociation) []string { return one(a.Error) },
		fnID:                       func(a *driver.QueryLogConfigAssociation) []string { return one(a.ID) },
		"resolverquerylogconfigid": func(a *driver.QueryLogConfigAssociation) []string { return one(a.ResolverQueryLogConfigID) },
		"resourceid":               func(a *driver.QueryLogConfigAssociation) []string { return one(a.ResourceID) },
		fnStatus:                   func(a *driver.QueryLogConfigAssociation) []string { return one(a.Status) },
	}
)

func ruleTargetIPs(r *driver.ResolverRule) []string {
	out := make([]string, 0, len(r.TargetIPs))

	for _, t := range r.TargetIPs {
		if t.IP != "" {
			out = append(out, t.IP)
		}

		if t.IPv6 != "" {
			out = append(out, t.IPv6)
		}
	}

	return out
}

// qlcDestinationService names the AWS service a query-log destination ARN
// points at, in the spelling the Destination filter documents.
func qlcDestinationService(arn string) string {
	parts := strings.SplitN(arn, ":", 4) //nolint:mnd // arn:partition:service:...

	if len(parts) < 3 { //nolint:mnd // need the service segment
		return ""
	}

	switch parts[2] {
	case "s3":
		return "S3"
	case "logs":
		return "CloudWatchLogs"
	case "firehose":
		return "KinesisFirehose"
	default:
		return ""
	}
}
