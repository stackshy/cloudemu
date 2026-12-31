package rds

import (
	"context"
	"net/url"
	"strconv"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// parseInstanceFilters reads the Filters.Filter.N.{Name,Values.Value.M} entries
// into a name→values map.
func parseInstanceFilters(form url.Values) map[string][]string {
	indices := awsquery.CollectIndices(form, "Filters.Filter")
	if len(indices) == 0 {
		return nil
	}

	out := make(map[string][]string, len(indices))

	for _, n := range indices {
		base := "Filters.Filter." + strconv.Itoa(n)

		name := form.Get(base + ".Name")
		if name == "" {
			continue
		}

		out[name] = awsquery.ListStrings(form, base+".Values.Value")
	}

	return out
}

func (h *Handler) findInstances(ctx context.Context, ids []string, filters map[string][]string) ([]rdsdriver.Instance, error) {
	finder, ok := h.db.(rdsdriver.InstanceFinder)
	if len(filters) == 0 || !ok {
		return h.db.DescribeInstances(ctx, ids)
	}

	return finder.FindInstances(ctx, ids, filters)
}
