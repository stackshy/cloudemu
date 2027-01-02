package cloudsql

import (
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpfilter"
)

// paginateInstances sorts instances by name and slices out one page using the
// offset-based pageToken and maxResults, mirroring Cloud SQL's instances.list
// paging. An empty/zero maxResults falls back to the shared default page size.
func paginateInstances(items []sqlInstance, pageToken, maxResults string) (pagination.Page[sqlInstance], error) {
	limit := 0

	if maxResults != "" {
		if n, err := strconv.Atoi(maxResults); err == nil && n > 0 {
			limit = n
		}
	}

	return pagination.KeyedPage(items, func(v sqlInstance) []string { return []string{v.Name} }, pagination.Ascending, pageToken, limit)
}

// filterInstances applies an instances.list filter: field:value or field=value
// terms over the wire form of an instance, such as
// settings.userLabels.env:prod, joined by spaces, AND or OR.
// https://cloud.google.com/sql/docs/mysql/admin-api/rest/v1/instances/list
func filterInstances(items []sqlInstance, expr string) ([]sqlInstance, error) {
	filter, err := gcpfilter.CompileAIP(expr)
	if err != nil {
		return nil, err
	}

	out := make([]sqlInstance, 0, len(items))

	for i := range items {
		if filter.Match(items[i]) {
			out = append(out, items[i])
		}
	}

	return out, nil
}
