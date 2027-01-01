package keyvault

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	maxResultsParam = "maxresults"
	skipTokenParam  = "$skiptoken"
)

// pageOf applies the Key Vault list paging parameters of r to items: maxresults
// caps the page and $skiptoken (an opaque offset issued in a previous nextLink)
// resumes after it. next is the nextLink for the following page, nil on the
// last. Without maxresults the whole list is returned. A $skiptoken the server
// did not issue is a 400, and ok is false once that error is written.
func pageOf[T any](w http.ResponseWriter, r *http.Request, items []T) (page []T, next *string, ok bool) {
	q := r.URL.Query()

	start, ok := skipOffset(q.Get(skipTokenParam), len(items))
	if !ok {
		writeCErr(w, cerrors.New(cerrors.InvalidArgument, "The $skiptoken query parameter is invalid."))

		return nil, nil, false
	}

	items = items[start:]

	limit, err := strconv.Atoi(q.Get(maxResultsParam))
	if err != nil || limit < 1 || limit >= len(items) {
		return items, nil, true
	}

	// Carry every other query parameter (api-version, includePending, ...) into
	// the next page.
	nq := url.Values{}

	for k, vs := range q {
		if k != skipTokenParam && k != maxResultsParam {
			nq[k] = vs
		}
	}

	nq.Set(maxResultsParam, strconv.Itoa(limit))
	nq.Set(skipTokenParam, base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(start+limit))))

	link := vaultBaseURL(r) + r.URL.Path + "?" + nq.Encode()

	return items[:limit], &link, true
}

// skipOffset decodes a $skiptoken into a list offset. An empty token is the
// first page; a token past the end (the list shrank between pages) is an empty
// last page; anything that doesn't decode to a positive offset is invalid.
func skipOffset(tok string, n int) (int, bool) {
	if tok == "" {
		return 0, true
	}

	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return 0, false
	}

	off, err := strconv.Atoi(string(raw))
	if err != nil || off < 1 {
		return 0, false
	}

	return min(off, n), true
}
