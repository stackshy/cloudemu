package spanner

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	sp "google.golang.org/api/spanner/v1"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// maxPageSize is the page served when pageSize is absent, zero or larger.
const maxPageSize = 1000

// paginate slices one page out of items, which arrive in a stable order. On a
// malformed token it writes a 400 and returns ok=false.
func paginate[T any](w http.ResponseWriter, r *http.Request, items []T) (page []T, next string, ok bool) {
	size, err := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if err != nil || size <= 0 || size > maxPageSize {
		size = maxPageSize
	}

	p, err := pagination.Paginate(items, r.URL.Query().Get("pageToken"), size)
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid pageToken")
		return nil, "", false
	}

	return p.Items, p.NextPageToken, true
}

// parseFilter reads ?filter as AND-ed field:value or field=value terms over the
// allowed fields. ":" matches a substring, "=" the whole value, both without
// regard to case. Anything richer is a 400 rather than a silently wrong list.
func parseFilter(w http.ResponseWriter, r *http.Request, allowed ...string) (func(map[string]string) bool, bool) {
	type term struct {
		field, value string
		exact        bool
	}

	var terms []term

	for _, raw := range strings.Fields(r.URL.Query().Get("filter")) {
		raw = strings.Trim(raw, "()")
		if raw == "" || raw == "AND" {
			continue
		}

		i := strings.IndexAny(raw, ":=")
		if i < 0 || !slices.Contains(allowed, strings.ToLower(raw[:i])) {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid", "unsupported filter term: "+raw)
			return nil, false
		}

		terms = append(terms, term{
			field: strings.ToLower(raw[:i]),
			value: strings.ToLower(strings.Trim(raw[i+1:], `"'`)),
			exact: raw[i] == '=',
		})
	}

	return func(fields map[string]string) bool {
		for _, t := range terms {
			got := strings.ToLower(fields[t.field])
			if got != t.value && (t.exact || !strings.Contains(got, t.value)) {
				return false
			}
		}

		return true
	}, true
}

// metadataType reads the @type of an operation's metadata.
func metadataType(op *sp.Operation) string {
	var meta struct {
		Type string `json:"@type"`
	}

	if json.Unmarshal(op.Metadata, &meta) != nil {
		return ""
	}

	return meta.Type
}
