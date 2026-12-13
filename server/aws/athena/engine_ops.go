package athena

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/athena/driver"
)

type getQueryRuntimeStatisticsRequest struct {
	QueryExecutionID string `json:"QueryExecutionId"`
}

type runtimeTimelineJSON struct {
	QueryQueueTimeInMillis           int64 `json:"QueryQueueTimeInMillis"`
	QueryPlanningTimeInMillis        int64 `json:"QueryPlanningTimeInMillis"`
	EngineExecutionTimeInMillis      int64 `json:"EngineExecutionTimeInMillis"`
	ServicePreProcessingTimeInMillis int64 `json:"ServicePreProcessingTimeInMillis"`
	ServiceProcessingTimeInMillis    int64 `json:"ServiceProcessingTimeInMillis"`
	TotalExecutionTimeInMillis       int64 `json:"TotalExecutionTimeInMillis"`
}

type runtimeRowsJSON struct {
	InputBytes  int64 `json:"InputBytes"`
	InputRows   int64 `json:"InputRows"`
	OutputBytes int64 `json:"OutputBytes"`
	OutputRows  int64 `json:"OutputRows"`
}

type queryStageJSON struct {
	StageID       int64  `json:"StageId"`
	State         string `json:"State"`
	ExecutionTime int64  `json:"ExecutionTime"`
	InputBytes    int64  `json:"InputBytes"`
	InputRows     int64  `json:"InputRows"`
	OutputBytes   int64  `json:"OutputBytes"`
	OutputRows    int64  `json:"OutputRows"`
}

type runtimeStatisticsJSON struct {
	Timeline    runtimeTimelineJSON `json:"Timeline"`
	Rows        runtimeRowsJSON     `json:"Rows"`
	OutputStage *queryStageJSON     `json:"OutputStage,omitempty"`
}

type getQueryRuntimeStatisticsResponse struct {
	QueryRuntimeStatistics runtimeStatisticsJSON `json:"QueryRuntimeStatistics"`
}

func (h *Handler) getQueryRuntimeStatistics(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *getQueryRuntimeStatisticsRequest) (any, error) {
		st, err := h.athena.GetQueryRuntimeStatistics(ctx, req.QueryExecutionID)
		if err != nil {
			return nil, err
		}

		out := runtimeStatisticsJSON{
			Timeline: runtimeTimelineJSON(st.Timeline),
			Rows:     runtimeRowsJSON(st.Rows),
		}

		if s := st.OutputStage; s != nil {
			stage := queryStageJSON(*s)
			out.OutputStage = &stage
		}

		return getQueryRuntimeStatisticsResponse{QueryRuntimeStatistics: out}, nil
	})
}

type listEngineVersionsRequest struct {
	NextToken  string `json:"NextToken"`
	MaxResults int32  `json:"MaxResults"`
}

type listEngineVersionsResponse struct {
	EngineVersions []engineVersionJSON `json:"EngineVersions"`
	NextToken      string              `json:"NextToken,omitempty"`
}

func (h *Handler) listEngineVersions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listEngineVersionsRequest) (any, error) {
		versions, next, err := h.athena.ListEngineVersions(ctx,
			driver.Pagination{NextToken: req.NextToken, MaxResults: req.MaxResults})
		if err != nil {
			return nil, err
		}

		out := make([]engineVersionJSON, 0, len(versions))
		for _, v := range versions {
			out = append(out, engineVersionJSON{
				SelectedEngineVersion:  v.SelectedEngineVersion,
				EffectiveEngineVersion: v.EffectiveEngineVersion,
			})
		}

		return listEngineVersionsResponse{EngineVersions: out, NextToken: next}, nil
	})
}

type listExecutorsRequest struct {
	SessionID  string `json:"SessionId"`
	NextToken  string `json:"NextToken"`
	MaxResults int32  `json:"MaxResults"`
}

type executorSummaryJSON struct {
	ExecutorID    string `json:"ExecutorId"`
	ExecutorState string `json:"ExecutorState,omitempty"`
	ExecutorType  string `json:"ExecutorType,omitempty"`
	ExecutorSize  int64  `json:"ExecutorSize,omitempty"`
}

type listExecutorsResponse struct {
	SessionID        string                `json:"SessionId"`
	ExecutorsSummary []executorSummaryJSON `json:"ExecutorsSummary"`
	NextToken        string                `json:"NextToken,omitempty"`
}

func (h *Handler) listExecutors(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listExecutorsRequest) (any, error) {
		execs, next, err := h.athena.ListExecutors(ctx, req.SessionID,
			driver.Pagination{NextToken: req.NextToken, MaxResults: req.MaxResults})
		if err != nil {
			return nil, err
		}

		out := make([]executorSummaryJSON, 0, len(execs))
		for _, e := range execs {
			out = append(out, executorSummaryJSON(e))
		}

		return listExecutorsResponse{SessionID: req.SessionID, ExecutorsSummary: out, NextToken: next}, nil
	})
}
