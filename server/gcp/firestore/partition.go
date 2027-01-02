package firestore

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
)

type partitionQueryRequest struct {
	StructuredQuery structuredQuery `json:"structuredQuery"`
	PartitionCount  aggInt64        `json:"partitionCount"`
	PageSize        json.Number     `json:"pageSize"`
	PageToken       string          `json:"pageToken"`
}

type partitionQueryResponse struct {
	Partitions    []queryCursor `json:"partitions,omitempty"`
	NextPageToken string        `json:"nextPageToken,omitempty"`
}

// partitionQuery handles POST .../documents:partitionQuery: it returns cursors
// that split a collection group, ordered by name, into ranges of similar size.
func (h *Handler) partitionQuery(w http.ResponseWriter, r *http.Request, base string) {
	var req partitionQueryRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	p, err := parseFirestorePath(base)
	if err != nil || p.parentPath() != "" {
		invalidArgument("parent must be the documents root of a database").write(w)
		return
	}

	size, serr := gcplist.PageSize(req.PageSize.String(), 0) // 0 is the paginator's default page
	if serr != nil {
		writeErr(w, serr)
		return
	}

	names, qerr := h.docs.PartitionQuery(r.Context(), driverQuery(p, &req.StructuredQuery), int(req.PartitionCount))
	if qerr != nil {
		writeErr(w, qerr)
		return
	}

	page, perr := pagination.KeyedPage(names, func(name string) []string { return []string{name} },
		func(a, b []string) int { return slices.Compare(strings.Split(a[0], "/"), strings.Split(b[0], "/")) }, req.PageToken, size)
	if perr != nil {
		invalidArgument("invalid pageToken").write(w)
		return
	}

	out := partitionQueryResponse{NextPageToken: page.NextPageToken}
	for _, name := range page.Items {
		out.Partitions = append(out.Partitions, queryCursor{Values: []value{{ReferenceValue: &name}}, Before: true})
	}

	writeJSON(w, http.StatusOK, out)
}
