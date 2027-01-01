package dynamodb

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// responsesMember holds the items of BatchGetItem and TransactGetItems.
const responsesMember = "Responses"

// batchWriteItem handles BatchWriteItem (puts/deletes across one or more
// tables in a single request).
func (h *Handler) batchWriteItem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RequestItems map[string][]batchWriteRequest `json:"RequestItems"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	tables := make(map[string][]dbdriver.BatchWrite, len(req.RequestItems))

	for table, requests := range req.RequestItems {
		writes := make([]dbdriver.BatchWrite, 0, len(requests))
		for i := range requests {
			writes = append(writes, requests[i].toDriver())
		}

		tables[table] = writes
	}

	if err := h.batcher().BatchWriteTables(r.Context(), tables); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{"UnprocessedItems": map[string]any{}})
}

type batchWriteRequest struct {
	PutRequest    *batchPutReq    `json:"PutRequest,omitempty"`
	DeleteRequest *batchDeleteReq `json:"DeleteRequest,omitempty"`
}

type batchPutReq struct {
	Item map[string]any `json:"Item"`
}

type batchDeleteReq struct {
	Key map[string]any `json:"Key"`
}

// presentItem decodes the item of a request that is there. One without
// attributes is empty and not nil, which would mean no request.
func presentItem(attrs map[string]any) map[string]any {
	if item := fromWireItem(attrs); item != nil {
		return item
	}

	return map[string]any{}
}

func (req *batchWriteRequest) toDriver() dbdriver.BatchWrite {
	switch {
	case req.PutRequest != nil:
		return dbdriver.BatchWrite{Put: presentItem(req.PutRequest.Item)}
	case req.DeleteRequest != nil:
		return dbdriver.BatchWrite{Delete: presentItem(req.DeleteRequest.Key)}
	default:
		return dbdriver.BatchWrite{}
	}
}

// batchGetItem handles BatchGetItem (gets across one or more tables). Each
// per-table entry may carry a ProjectionExpression (with ExpressionAttributeNames
// placeholders); when present, only the named attributes are returned for that
// table's items. Otherwise all attributes are returned.
func (h *Handler) batchGetItem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RequestItems map[string]struct {
			Keys                     []map[string]any  `json:"Keys"`
			ProjectionExpression     string            `json:"ProjectionExpression"`
			ExpressionAttributeNames map[string]string `json:"ExpressionAttributeNames"`
		} `json:"RequestItems"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	tables := make(map[string]dbdriver.BatchGet, len(req.RequestItems))

	for table, spec := range req.RequestItems {
		keys := make([]map[string]any, 0, len(spec.Keys))
		for _, k := range spec.Keys {
			keys = append(keys, fromWireItem(k))
		}

		tables[table] = dbdriver.BatchGet{Keys: keys, Projection: dbdriver.ItemProjection{
			Expression: spec.ProjectionExpression, Names: spec.ExpressionAttributeNames,
		}}
	}

	found, err := h.batcher().BatchGetTables(r.Context(), tables)
	if err != nil {
		writeErr(w, err)
		return
	}

	responses := make(map[string][]map[string]any, len(found))

	for table, items := range found {
		out := make([]map[string]any, 0, len(items))
		for _, item := range items {
			out = append(out, toWireItem(item))
		}

		responses[table] = out
	}

	wire.WriteJSON(w, map[string]any{
		responsesMember:   responses,
		"UnprocessedKeys": map[string]any{},
	})
}
