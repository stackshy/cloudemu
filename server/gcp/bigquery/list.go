package bigquery

import (
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

const (
	// defaultPageSize is the page size of a list without maxResults. A larger
	// maxResults is allowed: https://cloud.google.com/bigquery/docs/paging-results.
	defaultPageSize = 10000
	maxResultsBits  = 32 // maxResults is a uint32

	// maxFilterTerms is the documented number of expressions a filter can hold.
	maxFilterTerms = 10
	anyLabelValue  = "*"
	filterAnd      = "AND"

	// listEtag is the fixed etag of every list page.
	listEtag = "cloudemu"

	// hiddenPrefix starts the ID of a hidden dataset.
	hiddenPrefix = "_"
)

func writeInvalidValue(w http.ResponseWriter, field, value string) {
	gcprest.WriteError(w, http.StatusBadRequest, "invalid",
		"Invalid value for "+field+": "+value+" is not a valid value")
}

// listPage returns the page of items that maxResults and pageToken select,
// ordered by id, and the next page token. On a bad parameter it writes a 400
// and returns ok=false.
func listPage[T any](
	w http.ResponseWriter, q url.Values, items []T, id func(T) string,
) (page []T, next string, ok bool) {
	params := gcplist.Params{Size: defaultPageSize, Token: q.Get("pageToken")}

	if raw := q.Get("maxResults"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, maxResultsBits)
		if err != nil {
			writeInvalidValue(w, "maxResults", raw)
			return nil, "", false
		}

		// The cap keeps the size positive where int has 32 bits.
		if n > math.MaxInt32 {
			n = math.MaxInt32
		}

		// No page needs to be larger than the list itself.
		if n > 0 {
			params.Size = min(int(n), len(items))
		}
	}

	page, next, err := gcplist.Page(items, id, params)
	if err != nil {
		writeInvalidValue(w, "pageToken", params.Token)
		return nil, "", false
	}

	return page, next, true
}

// selectDatasets returns the datasets that the all and filter parameters of
// datasets.list select. On a bad parameter it writes a 400 and returns ok=false.
func selectDatasets(w http.ResponseWriter, q url.Values, datasets []*driver.Dataset) (kept []*driver.Dataset, ok bool) {
	all := false

	if raw := q.Get("all"); raw != "" {
		var err error
		if all, err = strconv.ParseBool(raw); err != nil {
			writeInvalidValue(w, "all", raw)
			return nil, false
		}
	}

	labels, ok := parseLabelFilter(q.Get("filter"))
	if !ok {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "Invalid value for filter: "+q.Get("filter")+
			". Expected up to 10 expressions of the form labels.key[:value], each with its own key, separated by spaces")

		return nil, false
	}

	for _, ds := range datasets {
		if (all || !strings.HasPrefix(ds.DatasetID, hiddenPrefix)) && matchLabels(ds.Labels, labels) {
			kept = append(kept, ds)
		}
	}

	return kept, true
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
