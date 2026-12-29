package ec2

import (
	"encoding/xml"
	"net/http"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const filterState = "state"

// pageNetworkingXML stable-sorts the already-filtered items by their id, then
// applies the request's MaxResults/NextToken paging, returning the page and the
// NextToken to echo (empty on the last page). The VPC-family Describe handlers
// share it so every resource paginates identically. The driver/memstore iterate
// in map order, so sorting first is what makes the base64 cursor stable across
// calls (matching how groupReservations sorts before paging DescribeInstances).
func pageNetworkingXML[X any](items []X, r *http.Request, idOf func(X) string) (page []X, next string) {
	sort.Slice(items, func(i, j int) bool { return idOf(items[i]) < idOf(items[j]) })

	return paginateXML(items, r.Form.Get("MaxResults"), r.Form.Get("NextToken"), idOf)
}

// stripCodePrefix removes the internal "<Code>: " routing marker some driver
// messages carry (used by the wire layer to pick the right EC2 error code) so it
// never leaks into the user-facing <Message>. Real EC2 messages carry no such
// prefix. The prefix is only trimmed when present, leaving other messages as-is.
func stripCodePrefix(msg, prefix string) string {
	return strings.TrimPrefix(msg, prefix)
}

// writeInvalidVPCIfMissing reports whether err is the driver's "referenced VPC
// does not exist" NotFound and, if so, answers InvalidVpcID.NotFound. The
// Create{Subnet,SecurityGroup,RouteTable} actions all take a VpcId; when that
// VPC is absent real EC2 reports InvalidVpcID.NotFound (the VPC is the missing
// resource) rather than the created resource's own NotFound code, which would
// wrongly tell the caller the not-yet-created subnet/group/table is missing.
func writeInvalidVPCIfMissing(w http.ResponseWriter, err error) bool {
	if cerrors.IsNotFound(err) && strings.Contains(strings.ToLower(cerrors.Message(err)), "vpc ") {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, codeVpcNotFound, cerrors.Message(err)))
		return true
	}

	return false
}

// writeReturnTrue writes the common EC2 "<return>true</return>" acknowledgement
// with a caller-supplied response root element (set at runtime via xml.Name).
// SDK output shapes ignore unknown fields, so a return element is harmless even
// for actions whose real response carries only a requestId.
func writeReturnTrue(w http.ResponseWriter, rootElement string) {
	awsquery.WriteXMLResponse(w, struct {
		XMLName   xml.Name
		Xmlns     string `xml:"xmlns,attr"`
		RequestID string `xml:"requestId"`
		Return    bool   `xml:"return"`
	}{
		XMLName:   xml.Name{Local: rootElement},
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}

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

	if err = f.CheckDescribeFilters(r.Context(), sample, filters); err != nil {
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
