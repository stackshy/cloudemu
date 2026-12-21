package keyvault

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
)

const (
	maxResultsParam = "maxresults"
	skipTokenParam  = "$skiptoken"
)

// pageOf applies the Key Vault list paging parameters of r to items: maxresults
// caps the page and $skiptoken (an opaque offset issued in a previous nextLink)
// resumes after it. next is the nextLink for the following page, nil on the
// last. Without maxresults the whole list is returned.
func pageOf[T any](r *http.Request, items []T) (page []T, next *string) {
	q := r.URL.Query()

	start := 0

	if tok := q.Get(skipTokenParam); tok != "" {
		if raw, err := base64.RawURLEncoding.DecodeString(tok); err == nil {
			if n, convErr := strconv.Atoi(string(raw)); convErr == nil && n > 0 && n <= len(items) {
				start = n
			}
		}
	}

	items = items[start:]

	limit, err := strconv.Atoi(q.Get(maxResultsParam))
	if err != nil || limit < 1 || limit >= len(items) {
		return items, nil
	}

	nq := url.Values{}
	if v := q.Get("api-version"); v != "" {
		nq.Set("api-version", v)
	}

	nq.Set(maxResultsParam, strconv.Itoa(limit))
	nq.Set(skipTokenParam, base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(start+limit))))

	link := vaultBaseURL(r) + r.URL.Path + "?" + nq.Encode()

	return items[:limit], &link
}
