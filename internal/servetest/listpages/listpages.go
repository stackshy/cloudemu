// Package listpages checks how the lists of the server handlers page: a page
// starts after the last item of the one before, also when that item is gone.
package listpages

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// List is one list call. Page returns the page of one item that token names.
type List struct {
	Want   []string // all items in the order of the list
	Page   func(token string) (items []string, next string)
	Delete func(item string)
}

// Check walks l one item at a time and deletes each item before it asks for
// the page after it.
func Check(t *testing.T, l List) {
	t.Helper()

	token := ""

	for i, want := range l.Want {
		items, next := l.Page(token)
		if !slices.Equal(items, []string{want}) {
			t.Fatalf("page %d: items %v, want %s", i+1, items, want)
		}

		last := i == len(l.Want)-1
		if last != (next == "") {
			t.Fatalf("page %d of %d: next token %q", i+1, len(l.Want), next)
		}

		if last {
			return
		}

		l.Delete(items[0])

		token = next
	}
}

// Call sends one request and returns the body and headers of the answer. It
// fails the test on a status other than 2xx. headers are name, value pairs.
func Call(t *testing.T, method, url, body string, headers ...string) (answer []byte, header http.Header) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	answer, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	if resp.StatusCode/100 != 2 { //nolint:mnd // the 2xx class
		t.Fatalf("%s %s: %d %s", method, url, resp.StatusCode, answer)
	}

	return answer, resp.Header
}

// Items reads the field of each object in the array key of a JSON answer, or
// the strings of the array when field is empty, and the token under next.
func Items(t *testing.T, answer []byte, key, field, next string) (items []string, token string) {
	t.Helper()

	var doc map[string]any
	if err := json.Unmarshal(answer, &doc); err != nil {
		t.Fatalf("%v: %s", err, answer)
	}

	all, _ := doc[key].([]any)
	for _, it := range all {
		if obj, ok := it.(map[string]any); ok {
			it = obj[field]
		}

		s, _ := it.(string)
		items = append(items, s)
	}

	token, _ = doc[next].(string)

	return items, token
}
