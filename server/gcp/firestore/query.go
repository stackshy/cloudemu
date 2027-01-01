package firestore

import (
	"encoding/json"
	"net/http"
	"strings"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

type runQueryRequest struct {
	readSelector

	StructuredQuery structuredQuery `json:"structuredQuery"`
}

type structuredQuery struct {
	From []struct {
		CollectionID   string `json:"collectionId"`
		AllDescendants bool   `json:"allDescendants"`
	} `json:"from"`
	Where   *queryFilter    `json:"where"`
	OrderBy []orderByClause `json:"orderBy"`
	Limit   int             `json:"limit"`
	Offset  int             `json:"offset"`
	StartAt *queryCursor    `json:"startAt"`
	EndAt   *queryCursor    `json:"endAt"`
	Select  *selectClause   `json:"select"`
}

type orderByClause struct {
	Field     fieldRef  `json:"field"`
	Direction direction `json:"direction"` // ASCENDING (default) or DESCENDING
}

// direction decodes an ORDER BY direction sent as its enum name ("DESCENDING")
// or its protobuf number (ASCENDING=1, DESCENDING=2).
type direction string

//nolint:gochecknoglobals // static lookup table
var directionNames = map[int]direction{1: "ASCENDING", 2: "DESCENDING"}

func (d *direction) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}

		*d = direction(v)

		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}

	*d = directionNames[n]

	return nil
}

// queryCursor is a startAt/endAt boundary: values align positionally to the
// orderBy fields, and before selects the inclusive/exclusive side.
type queryCursor struct {
	Values []value `json:"values"`
	Before bool    `json:"before"`
}

type selectClause struct {
	Fields []fieldRef `json:"fields"`
}

// queryFilter mirrors StructuredQuery.Filter: a single fieldFilter, a
// compositeFilter (AND/OR) of nested filters, or a unaryFilter.
type queryFilter struct {
	FieldFilter     *fieldFilter     `json:"fieldFilter"`
	CompositeFilter *compositeFilter `json:"compositeFilter"`
	UnaryFilter     *unaryFilter     `json:"unaryFilter"`
}

type fieldRef struct {
	FieldPath string `json:"fieldPath"`
}

type fieldFilter struct {
	Field fieldRef `json:"field"`
	Op    fieldOp  `json:"op"`
	Value value    `json:"value"`
}

type compositeFilter struct {
	Op      compositeOp   `json:"op"`
	Filters []queryFilter `json:"filters"`
}

type unaryFilter struct {
	Op    unaryOp  `json:"op"`
	Field fieldRef `json:"field"`
}

// fieldOp decodes a FieldFilter operator sent either as its enum name
// ("EQUAL") or its protobuf number (5), as the REST client does.
type fieldOp string

func (o *fieldOp) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}

		*o = fieldOp(v)

		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}

	*o = fieldOpNames[n] // unknown numbers stay "" and fail downstream

	return nil
}

// compositeOp decodes a CompositeFilter operator name or number (AND=1, OR=2).
type compositeOp string

const (
	compositeAnd compositeOp = "AND"
	compositeOr  compositeOp = "OR"
)

func (o *compositeOp) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}

		*o = compositeOp(v)

		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}

	*o = compositeOpNames[n] // unknown numbers stay "" and fail downstream

	return nil
}

// unaryOp decodes a UnaryFilter operator name or number (IS_NAN=2, IS_NULL=3,
// IS_NOT_NAN=4, IS_NOT_NULL=5).
type unaryOp string

func (o *unaryOp) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}

		*o = unaryOp(v)

		return nil
	}

	var n int
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}

	*o = unaryOpNames[n]

	return nil
}

// runQueryResponseEntry mirrors google.firestore.v1.RunQueryResponse. An entry
// with a Transaction has no other field.
type runQueryResponseEntry struct {
	Transaction string    `json:"transaction,omitempty"`
	Document    *document `json:"document,omitempty"`
	ReadTime    string    `json:"readTime,omitempty"`
}

// runQuery handles POST .../documents:runQuery. Its base path is the parent the
// queried collections are below: the documents root or a document.
func (h *Handler) runQuery(w http.ResponseWriter, r *http.Request, base string) {
	var req runQueryRequest

	if !decodeJSON(w, r, &req) {
		return
	}

	if !req.NewTransaction.supported(w) {
		return
	}

	p, perr := parseFirestorePath(base)
	if perr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", perr.Error())
		return
	}

	res, err := h.docs.RunQuery(r.Context(), req.query(p, &req.StructuredQuery))
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("[")) //nolint:errcheck // best-effort streaming response

	now := wireTime(res.ReadTime)

	if res.Transaction != "" {
		_ = json.NewEncoder(w).Encode(runQueryResponseEntry{Transaction: res.Transaction})

		// The Node client builds a snapshot only when some entry has a readTime.
		if len(res.Documents) == 0 {
			w.Write([]byte(",")) //nolint:errcheck // best-effort
			_ = json.NewEncoder(w).Encode(runQueryResponseEntry{ReadTime: now})
		}
	}

	for i := range res.Documents {
		if i > 0 || res.Transaction != "" {
			w.Write([]byte(",")) //nolint:errcheck // best-effort
		}

		found := &res.Documents[i]
		p.collection = found.Collection
		doc := mapToDocument(found.Item, p, found.ID)

		_ = json.NewEncoder(w).Encode(runQueryResponseEntry{Document: &doc, ReadTime: now})
	}

	w.Write([]byte("]")) //nolint:errcheck // best-effort
}

// driverQuery decodes a structured query that runs below parent.
func driverQuery(parent firestorePath, q *structuredQuery) dbdriver.FirestoreQuery {
	out := dbdriver.FirestoreQuery{
		Project: parent.project, Database: parent.database, Parent: parent.parentPath(),
		Where: driverFilter(q.Where), StartAt: driverCursor(q.StartAt), EndAt: driverCursor(q.EndAt),
		Offset: q.Offset, Limit: q.Limit,
	}

	for _, from := range q.From {
		out.From = append(out.From, dbdriver.FirestoreCollectionSelector(from))
	}

	for _, o := range q.OrderBy {
		out.OrderBy = append(out.OrderBy, dbdriver.FirestoreOrder{
			Path: o.Field.FieldPath, Descending: strings.EqualFold(string(o.Direction), "DESCENDING"),
		})
	}

	if q.Select != nil {
		out.Select = make([]string, len(q.Select.Fields)) // an empty select is a select
		for i, f := range q.Select.Fields {
			out.Select[i] = f.FieldPath
		}
	}

	return out
}

func driverCursor(c *queryCursor) *dbdriver.FirestoreCursor {
	if c == nil {
		return nil
	}

	return &dbdriver.FirestoreCursor{Values: goValues(c.Values), Before: c.Before}
}

func driverFilter(f *queryFilter) *dbdriver.FirestoreFilter {
	if f == nil {
		return nil
	}

	var out dbdriver.FirestoreFilter

	switch {
	case f.FieldFilter != nil:
		out = dbdriver.FirestoreFilter{
			Kind: dbdriver.FirestoreCompare, Op: string(f.FieldFilter.Op), Path: f.FieldFilter.Field.FieldPath,
			Value: firestoreValueToGo(f.FieldFilter.Value),
		}
	case f.CompositeFilter != nil:
		out = dbdriver.FirestoreFilter{Kind: dbdriver.FirestoreComposite, Op: string(f.CompositeFilter.Op)}
		for i := range f.CompositeFilter.Filters {
			out.Filters = append(out.Filters, *driverFilter(&f.CompositeFilter.Filters[i]))
		}
	case f.UnaryFilter != nil:
		out = dbdriver.FirestoreFilter{
			Kind: dbdriver.FirestoreUnary, Op: string(f.UnaryFilter.Op), Path: f.UnaryFilter.Field.FieldPath,
		}
	}

	return &out
}
