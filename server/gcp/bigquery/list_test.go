package bigquery_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	provbq "github.com/stackshy/cloudemu/v2/providers/gcp/bigquery"
	srvbq "github.com/stackshy/cloudemu/v2/server/gcp/bigquery"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// listIDs returns the ids of one list page, and its next page token.
func listIDs(t *testing.T, ts *httptest.Server, path, collection string) (ids []string, next string) {
	t.Helper()

	page := mustDo(t, ts, http.MethodGet, path, "")
	items, _ := page[collection].([]any)

	for _, it := range items {
		id, _ := it.(map[string]any)["id"].(string)
		ids = append(ids, id[strings.LastIndexAny(id, ":.")+1:])
	}

	next, _ = page["nextPageToken"].(string)

	return ids, next
}

func wantIDs(t *testing.T, got []string, want ...string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
}

// TestListPagination walks datasets.list and tables.list in pages of two.
func TestListPagination(t *testing.T) {
	ts := newServer(t)
	tables := datasetsPath() + "/r1/tables"

	for _, id := range []string{"r3", "r1", "r2"} {
		mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"`+id+`"}}`)
	}

	for _, id := range []string{"r3", "r1", "r2"} {
		mustDo(t, ts, http.MethodPost, tables, `{"tableReference":{"tableId":"`+id+`"}}`)
	}

	for collection, path := range map[string]string{"datasets": datasetsPath(), "tables": tables} {
		t.Run(collection, func(t *testing.T) {
			ids, next := listIDs(t, ts, path+"?maxResults=2", collection)
			wantIDs(t, ids, "r1", "r2")

			if next == "" {
				t.Fatal("no nextPageToken on a page that is not the last")
			}

			ids, next = listIDs(t, ts, path+"?maxResults=2&pageToken="+next, collection)
			wantIDs(t, ids, "r3")

			if next != "" {
				t.Fatalf("nextPageToken = %q on the last page", next)
			}

			for _, query := range []string{"", "?maxResults=0", "?maxResults=3", "?maxResults=2147483648", "?maxResults=4294967295"} {
				ids, next = listIDs(t, ts, path+query, collection)
				wantIDs(t, ids, "r1", "r2", "r3")

				if next != "" {
					t.Fatalf("%q: nextPageToken = %q, want none", query, next)
				}
			}

			wantInvalid(t, ts, http.MethodGet, path+"?maxResults=-1", "", "-1")
			wantInvalid(t, ts, http.MethodGet, path+"?maxResults=ten", "", "maxResults")
			wantInvalid(t, ts, http.MethodGet, path+"?pageToken=bogus", "", "pageToken")
		})
	}

	// totalItems counts the dataset's tables, not the page's.
	if page := mustDo(t, ts, http.MethodGet, tables+"?maxResults=1", ""); page["totalItems"] != float64(3) {
		t.Fatalf("totalItems = %v, want 3", page["totalItems"])
	}
}

// TestDatasetLabelFilter covers the filter forms of
// https://cloud.google.com/bigquery/docs/filtering-labels.
func TestDatasetLabelFilter(t *testing.T) {
	ts := newServer(t)

	for id, labels := range map[string]string{
		"d1": `{"dept":"shipping","loc":"usa"}`,
		"d2": `{"dept":"shipping"}`,
		"d3": `{"dept":"sales","tag":""}`,
		"d4": `{}`,
	} {
		mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"`+id+`"},"labels":`+labels+`}`)
	}

	list := func(filter, more string) ([]string, string) {
		return listIDs(t, ts, datasetsPath()+"?filter="+url.QueryEscape(filter)+more, "datasets")
	}

	for filter, want := range map[string][]string{
		"":                                  {"d1", "d2", "d3", "d4"},
		"labels.dept:shipping":              {"d1", "d2"},
		"labels.dept:Shipping":              nil,
		"labels.dept":                       {"d1", "d2", "d3"},
		"labels.dept:*":                     {"d1", "d2", "d3"},
		"labels.dept:shipping labels.loc":   {"d1"},
		"labels.dept:sales AND labels.tag":  {"d3"},
		"labels.absent":                     nil,
		"labels.dept:shipping labels.tag:*": nil,
	} {
		ids, _ := list(filter, "")
		if !slices.Equal(ids, want) {
			t.Errorf("filter %q = %v, want %v", filter, ids, want)
		}
	}

	// Pages are cut from the filtered result.
	ids, next := list("labels.dept", "&maxResults=2")
	wantIDs(t, ids, "d1", "d2")

	ids, next = list("labels.dept", "&maxResults=2&pageToken="+next)
	wantIDs(t, ids, "d3")

	if next != "" {
		t.Fatalf("nextPageToken = %q on the last page", next)
	}

	tooMany := make([]string, 11)
	for i := range tooMany {
		tooMany[i] = "labels.k" + string(rune('a'+i))
	}

	// Ten expressions are the documented maximum.
	ids, _ = list(strings.Join(tooMany[1:], " "), "")
	wantIDs(t, ids)

	for _, filter := range []string{
		"dept:shipping", "labels.", "labels.:x", "labels.dept OR labels.loc", "AND labels.dept", "labels.dept AND",
		"labels.dept:sales labels.dept:shipping", strings.Join(tooMany, " "),
	} {
		wantInvalid(t, ts, http.MethodGet, datasetsPath()+"?filter="+url.QueryEscape(filter), "", "filter")
	}
}

// TestListHiddenDatasets covers the all parameter: a dataset whose name begins
// with an underscore is listed only on request.
func TestListHiddenDatasets(t *testing.T) {
	ts := newServer(t)

	for _, id := range []string{"_hidden", "shown"} {
		mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"`+id+`"}}`)
	}

	for query, want := range map[string][]string{
		"":           {"shown"},
		"?all=false": {"shown"},
		"?all=true":  {"_hidden", "shown"},
	} {
		ids, _ := listIDs(t, ts, datasetsPath()+query, "datasets")
		wantIDs(t, ids, want...)
	}

	wantInvalid(t, ts, http.MethodGet, datasetsPath()+"?all=maybe", "", "maybe")
	hidden := mustDo(t, ts, http.MethodGet, datasetsPath()+"/_hidden", "")
	ref, _ := hidden["datasetReference"].(map[string]any)

	if hidden["id"] != wireProject+":_hidden" || ref["datasetId"] != "_hidden" {
		t.Fatalf("id = %v, datasetReference = %v, want the _hidden dataset", hidden["id"], ref)
	}
}

// TestListPageWalk changes the project between two pages: the token names the
// last item, so no dataset is repeated or skipped.
func TestListPageWalk(t *testing.T) {
	ts := newServer(t)

	insert := func(id string) {
		mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"`+id+`"}}`)
	}

	for _, id := range []string{"b", "c", "d", "e"} {
		insert(id)
	}

	ids, next := listIDs(t, ts, datasetsPath()+"?maxResults=2", "datasets")
	wantIDs(t, ids, "b", "c")

	insert("a")

	if status, body := do(t, ts, http.MethodDelete, datasetsPath()+"/c", ""); status != http.StatusNoContent {
		t.Fatalf("delete = %d %v", status, body)
	}

	ids, next = listIDs(t, ts, datasetsPath()+"?maxResults=2&pageToken="+next, "datasets")
	wantIDs(t, ids, "d", "e")

	if next != "" {
		t.Fatalf("nextPageToken = %q on the last page", next)
	}

	// A missing dataset comes before a page token that cannot be read.
	msg := wantError(t, ts, http.MethodGet, datasetsPath()+"/absent/tables?pageToken=bogus", "",
		http.StatusNotFound, "notFound", "NOT_FOUND")
	if !strings.Contains(msg, wireProject+":absent") {
		t.Fatalf("missing dataset error = %q, want %s:absent", msg, wireProject)
	}
}

// TestListDefaultPageSize covers the page size of a list without maxResults,
// https://cloud.google.com/bigquery/docs/paging-results.
func TestListDefaultPageSize(t *testing.T) {
	const pageSize = 10000

	m := provbq.New(config.NewOptions())
	ts := httptest.NewServer(srvbq.New(m))
	t.Cleanup(ts.Close)

	mustDo(t, ts, http.MethodPost, datasetsPath(), `{"datasetReference":{"datasetId":"big"}}`)

	for i := range pageSize + 1 {
		_, err := m.InsertTable(context.Background(), wireProject, "big", &driver.Table{TableID: fmt.Sprintf("t%05d", i)})
		if err != nil {
			t.Fatal(err)
		}
	}

	ids, next := listIDs(t, ts, datasetsPath()+"/big/tables", "tables")
	if len(ids) != pageSize || next == "" {
		t.Fatalf("first page = %d tables, token %q, want %d and a token", len(ids), next, pageSize)
	}

	ids, next = listIDs(t, ts, datasetsPath()+"/big/tables?pageToken="+next, "tables")
	wantIDs(t, ids, "t10000")

	if next != "" {
		t.Fatalf("nextPageToken = %q on the last page", next)
	}
}
