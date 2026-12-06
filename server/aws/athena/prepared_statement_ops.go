package athena

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

type preparedStatementJSON struct {
	StatementName    string   `json:"StatementName"`
	QueryStatement   string   `json:"QueryStatement"`
	WorkGroupName    string   `json:"WorkGroupName"`
	Description      string   `json:"Description,omitempty"`
	LastModifiedTime *float64 `json:"LastModifiedTime,omitempty"`
}

type preparedStatementSummaryJSON struct {
	StatementName    string   `json:"StatementName"`
	LastModifiedTime *float64 `json:"LastModifiedTime,omitempty"`
}

func preparedStatementToWire(ps *driver.PreparedStatement) preparedStatementJSON {
	return preparedStatementJSON{
		StatementName:    ps.StatementName,
		QueryStatement:   ps.QueryStatement,
		WorkGroupName:    ps.WorkGroup,
		Description:      ps.Description,
		LastModifiedTime: epochOrNil(ps.LastModifiedTime),
	}
}

type preparedStatementRequest struct {
	StatementName  string `json:"StatementName"`
	WorkGroup      string `json:"WorkGroup"`
	QueryStatement string `json:"QueryStatement"`
	Description    string `json:"Description"`
}

func (r *preparedStatementRequest) toDriver() driver.PreparedStatement {
	return driver.PreparedStatement{
		StatementName:  r.StatementName,
		WorkGroup:      r.WorkGroup,
		QueryStatement: r.QueryStatement,
		Description:    r.Description,
	}
}

func (h *Handler) createPreparedStatement(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *preparedStatementRequest) (any, error) {
		if err := h.athena.CreatePreparedStatement(ctx, req.toDriver()); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

func (h *Handler) updatePreparedStatement(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *preparedStatementRequest) (any, error) {
		if err := h.athena.UpdatePreparedStatement(ctx, req.toDriver()); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

type preparedStatementNameRequest struct {
	StatementName string `json:"StatementName"`
	WorkGroup     string `json:"WorkGroup"`
}

type getPreparedStatementResponse struct {
	PreparedStatement preparedStatementJSON `json:"PreparedStatement"`
}

func (h *Handler) getPreparedStatement(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *preparedStatementNameRequest) (any, error) {
		ps, err := h.athena.GetPreparedStatement(ctx, req.WorkGroup, req.StatementName)
		if err != nil {
			return nil, err
		}

		return getPreparedStatementResponse{PreparedStatement: preparedStatementToWire(ps)}, nil
	})
}

func (h *Handler) deletePreparedStatement(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *preparedStatementNameRequest) (any, error) {
		if err := h.athena.DeletePreparedStatement(ctx, req.WorkGroup, req.StatementName); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

type listPreparedStatementsRequest struct {
	WorkGroup  string `json:"WorkGroup"`
	NextToken  string `json:"NextToken"`
	MaxResults int32  `json:"MaxResults"`
}

type listPreparedStatementsResponse struct {
	PreparedStatements []preparedStatementSummaryJSON `json:"PreparedStatements"`
	NextToken          string                         `json:"NextToken,omitempty"`
}

func (h *Handler) listPreparedStatements(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listPreparedStatementsRequest) (any, error) {
		items, next, err := h.athena.ListPreparedStatements(ctx, req.WorkGroup,
			driver.Pagination{NextToken: req.NextToken, MaxResults: req.MaxResults})
		if err != nil {
			return nil, err
		}

		out := make([]preparedStatementSummaryJSON, 0, len(items))
		for i := range items {
			out = append(out, preparedStatementSummaryJSON{
				StatementName:    items[i].StatementName,
				LastModifiedTime: epochOrNil(items[i].LastModifiedTime),
			})
		}

		return listPreparedStatementsResponse{PreparedStatements: out, NextToken: next}, nil
	})
}

type batchGetPreparedStatementRequest struct {
	PreparedStatementNames []string `json:"PreparedStatementNames"`
	WorkGroup              string   `json:"WorkGroup"`
}

func (h *Handler) batchGetPreparedStatement(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *batchGetPreparedStatementRequest) (any, error) {
		found, missing, err := h.athena.BatchGetPreparedStatement(ctx, req.WorkGroup, req.PreparedStatementNames)
		if err != nil {
			return nil, err
		}

		return map[string]any{
			"PreparedStatements":                wireList(found, preparedStatementToWire),
			"UnprocessedPreparedStatementNames": unprocessedToWire(missing, "StatementName"),
		}, nil
	})
}
