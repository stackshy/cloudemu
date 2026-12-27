package firestore

import (
	"encoding/json"
	"net/http"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/firestorevalue"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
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

	if aerr := validatePartitionQuery(&req); aerr != nil {
		aerr.write(w)
		return
	}

	size, err := parsePageSize(req.PageSize.String(), 0) // 0 is the paginator's default page
	if err != nil {
		writeErr(w, err)
		return
	}

	items, serr := h.scanCollectionGroup(r.Context(), p, req.StructuredQuery.From[0].CollectionID)
	if serr != nil {
		writeErr(w, serr)
		return
	}

	sort.Slice(items, func(i, j int) bool { return firestorevalue.ComparePaths(itemName(items[i]), itemName(items[j])) < 0 })

	page, perr := pagination.Paginate(splitPoints(items, p, int(req.PartitionCount)), req.PageToken, size)
	if perr != nil {
		invalidArgument("invalid pageToken").write(w)
		return
	}

	writeJSON(w, http.StatusOK, partitionQueryResponse{Partitions: page.Items, NextPageToken: page.NextPageToken})
}

func validatePartitionQuery(req *partitionQueryRequest) *apiError {
	q := &req.StructuredQuery

	switch {
	case req.PartitionCount <= 0:
		return invalidArgument("partitionCount must be positive")
	case len(q.From) != 1 || !q.From[0].AllDescendants:
		return invalidArgument("partitionQuery requires a collection group query (allDescendants)")
	case hasUnpartitionableClause(q):
		return invalidArgument("partitionQuery does not support filters, limits, offsets, cursors or projections")
	}

	for _, o := range q.OrderBy {
		if o.Field.FieldPath != fieldName || isDescending(o.Direction) {
			return invalidArgument("partitionQuery only supports ordering by __name__ ascending")
		}
	}

	return nil
}

func hasUnpartitionableClause(q *structuredQuery) bool {
	bounded := q.StartAt != nil || q.EndAt != nil || q.Limit != nil || q.Offset != 0

	return bounded || q.Where != nil || q.Select != nil
}

// splitPoints picks up to count evenly spaced documents as partition cursors.
func splitPoints(items []map[string]any, base firestorePath, count int) []queryCursor {
	n := min(count, len(items)-1)

	var out []queryCursor

	for i := 1; i <= n; i++ {
		item := items[i*len(items)/(n+1)]
		name := "projects/" + base.project + "/databases/" + base.database + "/documents/" + itemName(item)
		out = append(out, queryCursor{Values: []value{{ReferenceValue: &name}}, Before: true})
	}

	return out
}
