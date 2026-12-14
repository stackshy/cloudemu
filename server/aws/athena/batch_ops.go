package athena

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

type updateNamedQueryRequest struct {
	NamedQueryID string `json:"NamedQueryId"`
	Name         string `json:"Name"`
	Description  string `json:"Description"`
	QueryString  string `json:"QueryString"`
}

func (h *Handler) updateNamedQuery(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *updateNamedQueryRequest) (any, error) {
		err := h.athena.UpdateNamedQuery(ctx, driver.UpdateNamedQueryInput{
			NamedQueryID: req.NamedQueryID,
			Name:         req.Name,
			Description:  req.Description,
			QueryString:  req.QueryString,
		})
		if err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

type batchGetNamedQueryRequest struct {
	NamedQueryIDs []string `json:"NamedQueryIds"`
}

func (h *Handler) batchGetNamedQuery(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *batchGetNamedQueryRequest) (any, error) {
		found, missing, err := h.athena.BatchGetNamedQuery(ctx, req.NamedQueryIDs)
		if err != nil {
			return nil, err
		}

		return map[string]any{
			"NamedQueries":             wireList(found, namedQueryToWire),
			"UnprocessedNamedQueryIds": unprocessedToWire(missing, "NamedQueryId"),
		}, nil
	})
}

type batchGetQueryExecutionRequest struct {
	QueryExecutionIDs []string `json:"QueryExecutionIds"`
}

func (h *Handler) batchGetQueryExecution(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *batchGetQueryExecutionRequest) (any, error) {
		found, missing, err := h.athena.BatchGetQueryExecution(ctx, req.QueryExecutionIDs)
		if err != nil {
			return nil, err
		}

		return map[string]any{
			"QueryExecutions":              wireList(found, queryExecutionToWire),
			"UnprocessedQueryExecutionIds": unprocessedToWire(missing, "QueryExecutionId"),
		}, nil
	})
}

// wireList converts each driver value to its wire shape, never returning nil.
func wireList[D, W any](in []D, conv func(*D) W) []W {
	out := make([]W, 0, len(in))
	for i := range in {
		out = append(out, conv(&in[i]))
	}

	return out
}

// unprocessedToWire renders the ids a BatchGet could not return, keyed under
// idField (NamedQueryId, QueryExecutionId or StatementName).
func unprocessedToWire(in []driver.UnprocessedID, idField string) []map[string]string {
	out := make([]map[string]string, 0, len(in))
	for _, u := range in {
		out = append(out, map[string]string{idField: u.ID, "ErrorCode": u.ErrorCode, "ErrorMessage": u.ErrorMessage})
	}

	return out
}
