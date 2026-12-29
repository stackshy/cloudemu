package ec2

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// describeNetwork answers a Describe call of the networking provider: with
// filtered when the request has filters, else with plain.
func describeNetwork[T any](
	h *Handler, r *http.Request, ids []string,
	plain func(context.Context, []string) ([]T, error),
	filtered func(netdriver.FilteredDescriber, context.Context, []string, []netdriver.DescribeFilter) ([]T, error),
) ([]T, error) {
	return describeWith(r, ids, h.vpc, toNetworkFilters(awsquery.Filters(r.Form)), plain, filtered)
}

// describeCompute is describeNetwork for the compute provider.
func describeCompute[T any](
	h *Handler, r *http.Request, ids []string,
	plain func(context.Context, []string) ([]T, error),
	filtered func(computedriver.FilteredDescriber, context.Context, []string, []computedriver.DescribeFilter) ([]T, error),
) ([]T, error) {
	return describeWith(r, ids, h.compute, toDriverFilters(awsquery.Filters(r.Form)), plain, filtered)
}

func describeWith[T, D, F any](
	r *http.Request, ids []string, provider any, filters []F,
	plain func(context.Context, []string) ([]T, error), filtered func(D, context.Context, []string, []F) ([]T, error),
) ([]T, error) {
	if len(filters) == 0 {
		return plain(r.Context(), ids)
	}

	d, ok := provider.(D)
	if !ok {
		return nil, errNoFilters()
	}

	return filtered(d, r.Context(), ids, filters)
}

func toNetworkFilters(in []awsquery.Filter) []netdriver.DescribeFilter {
	out := make([]netdriver.DescribeFilter, 0, len(in))
	for _, f := range in {
		out = append(out, netdriver.DescribeFilter(f))
	}

	return out
}

func errNoFilters() error {
	return cerrors.New(cerrors.Unimplemented, "this driver does not model filters")
}

// mapXML renders the items of a Describe call.
func mapXML[T, X any](items []T, toXML func(*T) X) []X {
	out := make([]X, 0, len(items))
	for i := range items {
		out = append(out, toXML(&items[i]))
	}

	return out
}
