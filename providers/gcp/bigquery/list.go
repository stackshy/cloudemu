package bigquery

import (
	"context"
	"encoding/base64"
	"math"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

const (
	// defaultPageSize is the page size of a list without MaxResults. A larger
	// MaxResults is allowed: https://cloud.google.com/bigquery/docs/paging-results.
	defaultPageSize = 10000

	// pageTokenPrefix starts a decoded page token; the ID of the last item of the
	// page before follows. Items added or deleted between two pages therefore
	// neither repeat an item nor skip one.
	pageTokenPrefix = "after:"

	// hiddenPrefix starts the ID of a hidden dataset.
	hiddenPrefix = "_"

	// maxFilterTerms is the documented number of expressions a filter can hold.
	maxFilterTerms = 10
	anyLabelValue  = "*"
	filterAnd      = "AND"
)

// ListDatasetsPage returns one page of the datasets that opts selects.
func (m *Mock) ListDatasetsPage(
	ctx context.Context, project string, opts driver.DatasetListOptions,
) (*driver.DatasetPage, error) {
	labels, ok := parseLabelFilter(opts.Filter)
	if !ok {
		return nil, invalidf("Invalid value for filter: %s. Expected up to %d expressions of the form labels.key[:value], "+
			"each with its own key, separated by spaces", opts.Filter, maxFilterTerms)
	}

	datasets, err := m.ListDatasets(ctx, project)
	if err != nil {
		return nil, err
	}

	var selected []*driver.Dataset

	for _, ds := range datasets {
		if (opts.All || !strings.HasPrefix(ds.DatasetID, hiddenPrefix)) && matchLabels(ds.Labels, labels) {
			selected = append(selected, ds)
		}
	}

	page, next, err := listPage(selected, func(ds *driver.Dataset) string { return ds.DatasetID }, opts.PageOptions)
	if err != nil {
		return nil, err
	}

	return &driver.DatasetPage{Datasets: page, NextPageToken: next}, nil
}

// ListTablesPage returns one page of the dataset's tables.
func (m *Mock) ListTablesPage(
	ctx context.Context, project, datasetID string, opts driver.PageOptions,
) (*driver.TablePage, error) {
	tables, err := m.ListTables(ctx, project, datasetID)
	if err != nil {
		return nil, err
	}

	page, next, err := listPage(tables, func(t *driver.Table) string { return t.TableID }, opts)
	if err != nil {
		return nil, err
	}

	return &driver.TablePage{Tables: page, NextPageToken: next, TotalItems: len(tables)}, nil
}

// listPage returns the page of items that opts selects, and the token of the
// next page, which is empty on the last one. Items must be in the order of id.
func listPage[T any](items []T, id func(T) string, opts driver.PageOptions) (page []T, next string, err error) {
	if opts.PageToken != "" {
		after, ok := decodePageToken(opts.PageToken)
		if !ok {
			return nil, "", invalidValue("pageToken", opts.PageToken)
		}

		items = items[sort.Search(len(items), func(i int) bool { return id(items[i]) > after }):]
	}

	size := defaultPageSize

	switch {
	case opts.MaxResults > math.MaxInt32:
		size = math.MaxInt32 // keeps the size positive where int has 32 bits
	case opts.MaxResults > 0:
		size = int(opts.MaxResults)
	}

	if len(items) <= size {
		return items, "", nil
	}

	return items[:size], encodePageToken(id(items[size-1])), nil
}

func encodePageToken(lastID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(pageTokenPrefix + lastID))
}

func decodePageToken(token string) (lastID string, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", false
	}

	return strings.CutPrefix(string(raw), pageTokenPrefix)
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
