package bigquery

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

func insertDatasets(t *testing.T, m *Mock, labels map[string]map[string]string) {
	t.Helper()

	for id, l := range labels {
		_, err := m.InsertDataset(context.Background(), testProject, &driver.Dataset{DatasetID: id, Labels: l})
		requireNoError(t, err)
	}
}

// datasetIDs returns the ids of one page of datasets, and the next page token.
func datasetIDs(t *testing.T, m *Mock, opts driver.DatasetListOptions) (ids []string, next string) {
	t.Helper()

	page, err := m.ListDatasetsPage(context.Background(), testProject, opts)
	requireNoError(t, err)

	for _, ds := range page.Datasets {
		ids = append(ids, ds.DatasetID)
	}

	return ids, page.NextPageToken
}

func wantIDs(t *testing.T, got []string, want ...string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

func TestListDatasetsPageHidden(t *testing.T) {
	m := newMock(t)
	insertDatasets(t, m, map[string]map[string]string{"_hidden": nil, "shown": nil})

	ids, _ := datasetIDs(t, m, driver.DatasetListOptions{})
	wantIDs(t, ids, "shown")

	ids, _ = datasetIDs(t, m, driver.DatasetListOptions{All: true})
	wantIDs(t, ids, "_hidden", "shown")

	// ListDatasets keeps returning every dataset.
	all, err := m.ListDatasets(context.Background(), testProject)
	requireNoError(t, err)

	if len(all) != 2 {
		t.Fatalf("ListDatasets returned %d datasets, want 2", len(all))
	}
}

func TestListDatasetsPageFilter(t *testing.T) {
	m := newMock(t)
	insertDatasets(t, m, map[string]map[string]string{
		"d1": {"dept": "shipping", "loc": "usa"}, "d2": {"dept": "shipping"}, "d3": {"dept": "sales", "tag": ""}, "d4": nil,
	})

	terms := make([]string, maxFilterTerms+1)
	for i := range terms {
		terms[i] = fmt.Sprintf("labels.k%d", i)
	}

	for filter, want := range map[string][]string{
		"":                                 {"d1", "d2", "d3", "d4"},
		"labels.dept:shipping":             {"d1", "d2"},
		"labels.dept:*":                    {"d1", "d2", "d3"},
		"labels.dept:shipping labels.loc":  {"d1"},
		"labels.dept:sales AND labels.tag": {"d3"},
		strings.Join(terms[1:], " "):       nil, // the documented maximum
	} {
		ids, _ := datasetIDs(t, m, driver.DatasetListOptions{Filter: filter})
		wantIDs(t, ids, want...)
	}

	for _, filter := range []string{
		"dept:shipping", "labels.", "labels.a OR labels.b", "AND labels.a", "labels.a AND", "labels.a labels.a:x",
		strings.Join(terms, " "),
	} {
		_, err := m.ListDatasetsPage(context.Background(), testProject, driver.DatasetListOptions{Filter: filter})
		if !cerrors.IsInvalidArgument(err) || !strings.Contains(err.Error(), filter) {
			t.Errorf("filter %q = %v, want InvalidArgument naming it", filter, err)
		}
	}
}

// TestListDatasetsPageWalk changes the project between two pages: the token
// names the last item, so no dataset is repeated or skipped.
func TestListDatasetsPageWalk(t *testing.T) {
	m := newMock(t)
	insertDatasets(t, m, map[string]map[string]string{"b": nil, "c": nil, "d": nil, "e": nil})

	opts := driver.DatasetListOptions{PageOptions: driver.PageOptions{MaxResults: 2}}
	ids, next := datasetIDs(t, m, opts)
	wantIDs(t, ids, "b", "c")

	insertDatasets(t, m, map[string]map[string]string{"a": nil})
	requireNoError(t, m.DeleteDataset(context.Background(), testProject, "c", false))

	opts.PageToken = next
	ids, next = datasetIDs(t, m, opts)
	wantIDs(t, ids, "d", "e")

	if next != "" {
		t.Fatalf("NextPageToken = %q on the last page", next)
	}

	opts.PageToken = "bogus"
	if _, err := m.ListDatasetsPage(context.Background(), testProject, opts); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("bogus page token = %v, want InvalidArgument", err)
	}
}

func TestListTablesPage(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	insertDatasets(t, m, map[string]map[string]string{"ds1": nil})

	for _, id := range []string{"t3", "t1", "t2"} {
		_, err := m.InsertTable(ctx, testProject, "ds1", &driver.Table{TableID: id})
		requireNoError(t, err)
	}

	page, err := m.ListTablesPage(ctx, testProject, "ds1", driver.PageOptions{MaxResults: 2})
	requireNoError(t, err)

	if len(page.Tables) != 2 || page.Tables[0].TableID != "t1" || page.NextPageToken == "" || page.TotalItems != 3 {
		t.Fatalf("first page = %+v, want t1, t2, a token and 3 tables in total", page)
	}

	page, err = m.ListTablesPage(ctx, testProject, "ds1", driver.PageOptions{MaxResults: 2, PageToken: page.NextPageToken})
	requireNoError(t, err)

	if len(page.Tables) != 1 || page.Tables[0].TableID != "t3" || page.NextPageToken != "" || page.TotalItems != 3 {
		t.Fatalf("last page = %+v, want t3, no token and 3 tables in total", page)
	}

	if _, err := m.ListTablesPage(ctx, testProject, "ds1", driver.PageOptions{PageToken: "bogus"}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("bogus page token = %v, want InvalidArgument", err)
	}

	if _, err := m.ListTablesPage(ctx, testProject, "absent", driver.PageOptions{}); !cerrors.IsNotFound(err) {
		t.Errorf("absent dataset = %v, want NotFound", err)
	}
}

// TestListPageSize covers the default page size and a MaxResults that does not
// fit a 32-bit int.
func TestListPageSize(t *testing.T) {
	items := make([]string, defaultPageSize+1)
	for i := range items {
		items[i] = fmt.Sprintf("%05d", i)
	}

	for maxResults, want := range map[uint32]int{
		0: defaultPageSize, 1: 1, defaultPageSize + 1: len(items), math.MaxInt32 + 1: len(items), math.MaxUint32: len(items),
	} {
		page, next, err := listPage(items, func(s string) string { return s }, driver.PageOptions{MaxResults: maxResults})
		requireNoError(t, err)

		if len(page) != want || (next == "") != (want == len(items)) {
			t.Errorf("MaxResults %d = %d items, token %q, want %d", maxResults, len(page), next, want)
		}
	}
}
