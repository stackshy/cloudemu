package ec2

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// keepResource reports whether a resource, given by its pointer, satisfies the
// filters of the request.
type keepResource func(resource any) bool

// networkFilter reads the filters of a Describe call for resources of the type of
// sample. The networking provider knows which ones that type has.
func (h *Handler) networkFilter(r *http.Request, sample any) (keepResource, error) {
	filters, f, err := h.networkFilters(r)
	if err != nil || len(filters) == 0 {
		return keepAll, err
	}

	err = f.CheckDescribeFilters(r.Context(), sample, filters)
	if err != nil {
		return nil, err
	}

	return func(resource any) bool { return f.MatchDescribeFilters(r.Context(), resource, filters) }, nil
}

func (h *Handler) networkFilters(r *http.Request) ([]netdriver.DescribeFilter, netdriver.DescribeFilterer, error) {
	filters := toNetworkFilters(awsquery.Filters(r.Form))

	f, ok := h.vpc.(netdriver.DescribeFilterer)
	if !ok && len(filters) > 0 {
		return nil, nil, errNoFilters()
	}

	return filters, f, nil
}

func toNetworkFilters(in []awsquery.Filter) []netdriver.DescribeFilter {
	out := make([]netdriver.DescribeFilter, 0, len(in))
	for _, f := range in {
		out = append(out, netdriver.DescribeFilter(f))
	}

	return out
}

// computeFilter is networkFilter for the resources of the compute provider.
func (h *Handler) computeFilter(r *http.Request, sample any) (keepResource, error) {
	filters := toDriverFilters(awsquery.Filters(r.Form))
	if len(filters) == 0 {
		return keepAll, nil
	}

	f, ok := h.compute.(computedriver.DescribeFilterer)
	if !ok {
		return nil, errNoFilters()
	}

	if err := f.CheckDescribeFilters(r.Context(), sample, filters); err != nil {
		return nil, err
	}

	return func(resource any) bool { return f.MatchDescribeFilters(r.Context(), resource, filters) }, nil
}

func keepAll(any) bool { return true }

func errNoFilters() error {
	return cerrors.New(cerrors.Unimplemented, "this driver does not model filters")
}

// filterXML renders the resources that satisfy the filters.
func filterXML[T, X any](items []T, keep keepResource, toXML func(*T) X) []X {
	out := make([]X, 0, len(items))

	for i := range items {
		if keep(&items[i]) {
			out = append(out, toXML(&items[i]))
		}
	}

	return out
}
