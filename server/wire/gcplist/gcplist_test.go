package gcplist

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCompute(t *testing.T) {
	tests := []struct {
		query   string
		want    int
		wantErr bool
	}{
		{"", ComputeMaxResults, false},
		{"maxResults=0", ComputeMaxResults, false},
		{"maxResults=2", 2, false},
		{"maxResults=500", 500, false},
		{"maxResults=501", 0, true},
		{"maxResults=-1", 0, true},
		{"maxResults=abc", 0, true},
	}

	for _, tc := range tests {
		q, _ := url.ParseQuery(tc.query)

		p, err := Compute(q)
		if tc.wantErr {
			if !errors.Is(err, ErrInvalidMaxResults) {
				t.Errorf("%q: err = %v, want ErrInvalidMaxResults", tc.query, err)
			}

			continue
		}

		if err != nil || p.Size != tc.want {
			t.Errorf("%q: size %d err %v, want %d", tc.query, p.Size, err, tc.want)
		}
	}
}

func TestPageWalk(t *testing.T) {
	items := []string{"e", "c", "a", "d", "b"}
	key := func(s string) string { return s }

	var (
		got   []string
		sizes []int
		token string
	)

	for {
		page, next, err := Page(append([]string(nil), items...), key, Params{Size: 2, Token: token})
		if err != nil {
			t.Fatalf("Page: %v", err)
		}

		got = append(got, page...)
		sizes = append(sizes, len(page))

		if next == "" {
			break
		}

		token = next
	}

	if strings.Join(got, "") != "abcde" {
		t.Errorf("walk = %v, want a..e once each in order", got)
	}

	if len(sizes) != 3 || sizes[0] != 2 || sizes[1] != 2 || sizes[2] != 1 {
		t.Errorf("page sizes = %v, want [2 2 1]", sizes)
	}

	if _, _, err := Page(items, key, Params{Size: 2, Token: "bogus!"}); !errors.Is(err, ErrInvalidPageToken) {
		t.Errorf("malformed token: err = %v, want ErrInvalidPageToken", err)
	}

	empty, next, err := Page([]string{}, key, Params{Size: 2})
	if err != nil || empty == nil || next != "" {
		t.Errorf("empty list: page %#v next %q err %v, want non-nil empty page", empty, next, err)
	}
}

// TestPageSurvivesChangesBetweenPages pins the keyset cursor: an insert
// before the cursor does not repeat an item, and deleting the items around
// the cursor neither repeats nor rejects the token.
func TestPageSurvivesChangesBetweenPages(t *testing.T) {
	key := func(s string) string { return s }

	first, token, err := Page([]string{"b", "d", "f", "h", "j"}, key, Params{Size: 2})
	if err != nil || strings.Join(first, "") != "bd" || token == "" {
		t.Fatalf("page 1 = %v %q %v", first, token, err)
	}

	tests := []struct {
		name  string
		items []string
		want  string
	}{
		{"insert before cursor", []string{"a", "b", "d", "f", "h", "j"}, "fh"},
		{"insert after cursor", []string{"b", "d", "e", "f", "h", "j"}, "ef"},
		{"cursor item deleted", []string{"b", "f", "h", "j"}, "fh"},
		{"everything after deleted", []string{"b"}, ""},
	}

	for _, tc := range tests {
		page, _, err := Page(tc.items, key, Params{Size: 2, Token: token})
		if err != nil || strings.Join(page, "") != tc.want {
			t.Errorf("%s: page %v err %v, want %q", tc.name, page, err, tc.want)
		}
	}
}

// orderItem is a list item in its JSON wire form. An operation carries
// insertTime in place of creationTimestamp.
type orderItem struct {
	Name              string `json:"name"`
	CreationTimestamp string `json:"creationTimestamp,omitempty"`
	InsertTime        string `json:"insertTime,omitempty"`
}

func orderItemName(i orderItem) string { return i.Name }

// walkOrder pages through items one at a time in the given orderBy and
// returns the names in the order they came back.
func walkOrder(t *testing.T, items []orderItem, orderBy string) string {
	t.Helper()

	var names string

	for token := ""; ; {
		q := url.Values{"maxResults": {"1"}, "orderBy": {orderBy}, "pageToken": {token}}
		w := httptest.NewRecorder()

		page, next, ok := FilterPage(w, httptest.NewRequest(http.MethodGet, "/?"+q.Encode(), http.NoBody), items, orderItemName)
		if !ok {
			t.Fatalf("orderBy=%q: %d %s", orderBy, w.Code, w.Body)
		}

		for _, it := range page {
			names += it.Name
		}

		if next == "" {
			return names
		}

		if len(names) > len(items) {
			t.Fatalf("orderBy=%q does not end: %s", orderBy, names)
		}

		token = next
	}
}

func TestFilterPageOrderBy(t *testing.T) {
	// b is the newest although its text sorts first, d ties with c, and e has
	// no creation time.
	items := []orderItem{
		{Name: "a", CreationTimestamp: "2026-01-01T10:00:00Z"},
		{Name: "b", CreationTimestamp: "2026-01-01T09:00:00-08:00"},
		{Name: "c", InsertTime: "2026-01-01T10:00:00.5Z"},
		{Name: "d", InsertTime: "2026-01-01T10:00:00.500Z"},
		{Name: "e"},
	}

	for orderBy, want := range map[string]string{
		"":                       "abcde",
		"name":                   "abcde",
		"name desc":              "edcba",
		"creationTimestamp desc": "bdcae",
	} {
		if got := walkOrder(t, items, orderBy); got != want {
			t.Errorf("orderBy=%q: walked %s, want %s", orderBy, got, want)
		}
	}
}

// TestFilterPageOrderByNameNotKey pins that orderBy=name sorts by the name
// even when the list pages by another key, as operations do.
func TestFilterPageOrderByNameNotKey(t *testing.T) {
	items := []orderItem{{Name: "a", InsertTime: "2"}, {Name: "b", InsertTime: "1"}}
	r := httptest.NewRequest(http.MethodGet, "/?orderBy=name", http.NoBody)

	page, _, ok := FilterPage(httptest.NewRecorder(), r, items, func(i orderItem) string { return i.InsertTime })
	if !ok || len(page) != 2 || page[0].Name != "a" {
		t.Errorf("orderBy=name = %v, want a then b", page)
	}
}

func TestAggregatedPageOrderBy(t *testing.T) {
	items := []Scoped[orderItem]{
		{Scope: "regions/r1", Item: orderItem{Name: "a"}},
		{Scope: "regions/r1", Item: orderItem{Name: "c"}},
		{Scope: "regions/r2", Item: orderItem{Name: "b"}},
	}
	r := httptest.NewRequest(http.MethodGet, "/?maxResults=2&orderBy=name+desc", http.NoBody)

	grouped, next, ok := AggregatedPage(httptest.NewRecorder(), r, items, orderItemName)
	if !ok || next == "" || len(grouped["regions/r1"]) != 1 || grouped["regions/r1"][0].Name != "c" || len(grouped["regions/r2"]) != 1 {
		t.Errorf("first page = %v next %q, want c and b", grouped, next)
	}
}

func TestListRejectsOrderBy(t *testing.T) {
	for _, orderBy := range []string{"nonexistentField", "name up", "name desc desc", "creationTimestamp", "name,creationTimestamp desc"} {
		q := url.Values{"orderBy": {orderBy}}
		w := httptest.NewRecorder()

		if _, _, ok := FilterPage(w, httptest.NewRequest(http.MethodGet, "/?"+q.Encode(), http.NoBody), []orderItem{}, orderItemName); ok {
			t.Errorf("orderBy=%q accepted", orderBy)
		}

		if body := w.Body.String(); w.Code != http.StatusBadRequest || !strings.Contains(body, `"reason":"invalid"`) ||
			!strings.Contains(body, "'orderBy': '"+orderBy+"'") {
			t.Errorf("orderBy=%q: %d %s, want 400 invalid naming the value", orderBy, w.Code, body)
		}
	}
}

// TestPageRejectsTokenOfOtherOrder pins that a token resumes only the order it
// was issued for: its cursor means nothing in another one.
func TestPageRejectsTokenOfOtherOrder(t *testing.T) {
	items := []orderItem{{Name: "a"}, {Name: "b"}}

	_, next, err := Page(items, orderItemName, Params{Size: 1, Order: orderNameDesc})
	if err != nil || next == "" {
		t.Fatalf("page 1: next %q err %v", next, err)
	}

	if _, _, err := Page(items, orderItemName, Params{Size: 1, Token: next}); !errors.Is(err, ErrInvalidPageToken) {
		t.Errorf("token of another order: err = %v, want ErrInvalidPageToken", err)
	}
}
