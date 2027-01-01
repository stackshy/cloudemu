package bigquery

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

const (
	maxResultsBits = 32 // maxResults is a uint32

	// defaultPageSize is the page size of a list without maxResults. A larger
	// maxResults is allowed: https://cloud.google.com/bigquery/docs/paging-results.
	defaultPageSize = 10000

	// listEtag is the fixed etag of every list page.
	listEtag = "cloudemu"

	// hiddenPrefix starts the ID of a hidden dataset.
	hiddenPrefix = "_"

	// maxFilterTerms is the documented number of expressions a filter can hold.
	maxFilterTerms = 10
	anyLabelValue  = "*"
	filterAnd      = "AND"
)

// pageParams is the paging parameters of one list request.
type pageParams struct {
	maxResults uint32 // 0 means defaultPageSize
	token      string
}

// datasetListParams is the parameters of one datasets.list request.
type datasetListParams struct {
	pageParams

	all    bool              // also list hidden datasets
	labels map[string]string // the value each label key must have
}

// selects reports whether the list request asks for ds.
func (p datasetListParams) selects(ds *driver.Dataset) bool {
	return (p.all || !strings.HasPrefix(ds.DatasetID, hiddenPrefix)) && matchLabels(ds.Labels, p.labels)
}

func writeInvalidValue(w http.ResponseWriter, field, value string) {
	gcprest.WriteCErr(w, cerrors.Newf(cerrors.InvalidArgument, "Invalid value for %s: %s is not a valid value", field, value))
}

// decodePageParams decodes the paging parameters of a list. On one that is not
// of its type it writes a 400 and returns ok=false.
func decodePageParams(w http.ResponseWriter, q url.Values) (p pageParams, ok bool) {
	p.token = q.Get("pageToken")

	if raw := q.Get("maxResults"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, maxResultsBits)
		if err != nil {
			writeInvalidValue(w, "maxResults", raw)
			return pageParams{}, false
		}

		p.maxResults = uint32(n)
	}

	return p, true
}

// decodeDatasetListParams decodes the parameters of datasets.list as
// decodePageParams does.
func decodeDatasetListParams(w http.ResponseWriter, q url.Values) (p datasetListParams, ok bool) {
	if raw := q.Get("all"); raw != "" {
		all, err := strconv.ParseBool(raw)
		if err != nil {
			writeInvalidValue(w, "all", raw)
			return datasetListParams{}, false
		}

		p.all = all
	}

	if p.pageParams, ok = decodePageParams(w, q); !ok {
		return datasetListParams{}, false
	}

	filter := q.Get("filter")
	if p.labels, ok = parseLabelFilter(filter); !ok {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for filter: %s. Expected up to %d expressions of the form labels.key[:value], "+
				"each with its own key, separated by spaces", filter, maxFilterTerms))

		return datasetListParams{}, false
	}

	return p, true
}

// pageOf returns the page p selects of items, which are in the order of id.
// On a page token it cannot read it writes a 400 and returns ok=false.
func pageOf[T any](
	w http.ResponseWriter, items []T, id func(T) string, p pageParams,
) (page []T, next string, ok bool) {
	size := uint64(defaultPageSize)
	if p.maxResults > 0 {
		size = uint64(p.maxResults)
	}

	// No page is longer than the list, which also keeps the size within an int.
	size = min(size, uint64(len(items)))

	page, next, err := gcplist.Page(items, id, gcplist.Params{Size: int(size), Token: p.token})
	if err != nil {
		writeInvalidValue(w, "pageToken", p.token)
		return nil, "", false
	}

	return page, next, true
}

// parseLabelFilter parses "labels.key[:value] ..." into the value each label
// key must have; terms are separated by spaces or AND. See
// https://cloud.google.com/bigquery/docs/filtering-labels.
func parseLabelFilter(filter string) (want map[string]string, ok bool) {
	want = map[string]string{}
	needTerm := false

	for _, term := range strings.Fields(filter) {
		if term == filterAnd {
			if needTerm || len(want) == 0 {
				return nil, false
			}

			needTerm = true

			continue
		}

		key, value, hasValue := strings.Cut(term, ":")
		key, isLabel := strings.CutPrefix(key, "labels.")

		if _, dup := want[key]; dup || !isLabel || key == "" || len(want) == maxFilterTerms {
			return nil, false
		}

		if !hasValue {
			value = anyLabelValue
		}

		want[key] = value
		needTerm = false
	}

	return want, !needTerm
}

func matchLabels(labels, want map[string]string) bool {
	for key, value := range want {
		if got, ok := labels[key]; !ok || value != anyLabelValue && got != value {
			return false
		}
	}

	return true
}
