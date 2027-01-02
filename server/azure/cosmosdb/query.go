package cosmosdb

import (
	"cmp"
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	"github.com/stackshy/cloudemu/v2/services/database/driver/cosmossql"
)

// allResults fetches the whole container so the SQL query is evaluated with
// full fidelity in the handler.
const (
	allResults      = 1 << 30
	defaultPageSize = 100
)

type queryBody struct {
	Query      string `json:"query"`
	Parameters []struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	} `json:"parameters"`
}

func (q queryBody) paramMap() map[string]any {
	m := make(map[string]any, len(q.Parameters))
	for _, p := range q.Parameters {
		m[p.Name] = p.Value
	}

	return m
}

func decodeQueryBody(w http.ResponseWriter, r *http.Request) (queryBody, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var q queryBody
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "invalid query JSON: "+err.Error()))
		return queryBody{}, false
	}

	return q, true
}

// pagesByDocument reports whether the rows of a query follow the container's
// document order one by one, so that a page can start after a document.
func pagesByDocument(stmt *cosmossql.Statement) bool {
	return stmt.PagesByDocument()
}

// queryPageByDocument reads documents from the continuation on until the page
// is full. The continuation is the driver's token of the last document read,
// so a document written or deleted between two pages does not shift the next.
func (h *Handler) queryPageByDocument(
	r *http.Request, coll string, cfg *dbdriver.TableConfig, stmt *cosmossql.Statement,
) (page []any, next string, err error) {
	size := maxItemCount(r)
	in := dbdriver.ScanInput{Table: coll, Limit: size, PageToken: r.Header.Get("X-Ms-Continuation")}
	page = []any{} // a page without rows is [] in the response, never null

	for {
		result, err := h.db.Scan(r.Context(), in)
		if err != nil {
			return nil, "", err
		}

		items := prepareQueryItems(r, coll, cfg, result.Items)

		rows, err := stmt.Eval(items)
		if err != nil {
			return nil, "", err
		}

		// A full page has a continuation only when another row follows it.
		if next != "" && len(rows) > 0 {
			return page, next, nil
		}

		page = append(page, rows...)

		if result.NextPageToken == "" {
			return page, "", nil
		}

		in.PageToken = result.NextPageToken

		if rest := size - len(page); rest > 0 {
			in.Limit = rest
		} else {
			next = cmp.Or(next, result.NextPageToken)
			in.Limit = size
		}
	}
}

// queryPageByOffset evaluates the query over the whole container and pages
// its result. The continuation is an offset into the result.
func (h *Handler) queryPageByOffset(
	r *http.Request, coll string, cfg *dbdriver.TableConfig, stmt *cosmossql.Statement,
) (page []any, next string, err error) {
	result, err := h.db.Scan(r.Context(), dbdriver.ScanInput{Table: coll, Limit: allResults})
	if err != nil {
		return nil, "", err
	}

	items := prepareQueryItems(r, coll, cfg, result.Items)

	rows, err := stmt.Eval(items)
	if err != nil {
		return nil, "", err
	}

	// Cosmos DB does not support continuation tokens for GROUP BY queries.
	if len(stmt.GroupBy) > 0 {
		return rows, "", nil
	}

	page, offset := pageDocs(rows, continuationOffset(r.Header.Get("X-Ms-Continuation")), maxItemCount(r))
	if offset > 0 {
		next = strconv.Itoa(offset)
	}

	return page, next, nil
}

// prepareQueryItems keeps documents in the request's partition and attaches
// their Cosmos system properties.
func prepareQueryItems(r *http.Request, coll string, cfg *dbdriver.TableConfig, items []map[string]any) []map[string]any {
	items = scopeToPartition(r, cfg, items)

	loc := newDocLocation(coll, cfg)
	for _, it := range items {
		addSystemProps(it, loc)
	}

	return items
}

func maxItemCount(r *http.Request) int {
	v := r.Header.Get("X-Ms-Max-Item-Count")
	if v == "" {
		return defaultPageSize
	}

	n, err := strconv.Atoi(v)
	if err != nil || n == 0 {
		return defaultPageSize
	}

	if n < 0 {
		return allResults
	}

	return n
}

func continuationOffset(tok string) int {
	if n, err := strconv.Atoi(tok); err == nil && n > 0 {
		return n
	}

	return 0
}

// pageDocs returns the page starting at start and the next continuation offset
// (0 when the page is the last). A page without rows is empty, not nil.
func pageDocs(docs []any, start, pageSize int) (page []any, next int) {
	if start >= len(docs) {
		return []any{}, 0
	}

	end := pagination.End(start, pageSize, len(docs))
	if end >= len(docs) {
		return docs[start:], 0
	}

	return docs[start:end], end
}

func numericValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	default:
		return 0, false
	}
}
