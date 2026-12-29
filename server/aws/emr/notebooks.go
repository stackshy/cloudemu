package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type notebookExecutionIDInput struct {
	NotebookExecutionID *string `json:"NotebookExecutionId"`
}

type startNotebookExecutionOutput struct {
	NotebookExecutionID string `json:"NotebookExecutionId"`
}

type describeNotebookExecutionOutput struct {
	NotebookExecution notebookExecutionWire `json:"NotebookExecution"`
}

// notebookExecutionWire mirrors the SDK NotebookExecution.
type notebookExecutionWire struct {
	NotebookExecutionID   string    `json:"NotebookExecutionId"`
	Arn                   string    `json:"Arn"`
	Status                string    `json:"Status"`
	StartTime             *float64  `json:"StartTime"`
	EndTime               *float64  `json:"EndTime,omitempty"`
	LastStateChangeReason string    `json:"LastStateChangeReason,omitempty"`
	Tags                  []tagWire `json:"Tags,omitempty"`
	driver.NotebookExecutionSettings
}

type listNotebookExecutionsInput struct {
	EditorID          *string  `json:"EditorId"`
	ExecutionEngineID *string  `json:"ExecutionEngineId"`
	Status            string   `json:"Status"`
	From              *float64 `json:"From"`
	To                *float64 `json:"To"`
	Marker            *string  `json:"Marker"`
}

type listNotebookExecutionsOutput struct {
	NotebookExecutions []notebookExecutionSummaryWire `json:"NotebookExecutions"`
	Marker             string                         `json:"Marker,omitempty"`
}

// notebookExecutionSummaryWire mirrors the SDK NotebookExecutionSummary.
type notebookExecutionSummaryWire struct {
	NotebookExecutionID   string             `json:"NotebookExecutionId"`
	NotebookExecutionName string             `json:"NotebookExecutionName,omitempty"`
	EditorID              string             `json:"EditorId,omitempty"`
	ExecutionEngineID     string             `json:"ExecutionEngineId"`
	NotebookS3Location    *driver.S3Location `json:"NotebookS3Location,omitempty"`
	Status                string             `json:"Status"`
	StartTime             *float64           `json:"StartTime"`
	EndTime               *float64           `json:"EndTime,omitempty"`
}

func toNotebookSummaryWire(n *notebookExecution) notebookExecutionSummaryWire {
	return notebookExecutionSummaryWire{
		NotebookExecutionID:   n.ID,
		NotebookExecutionName: n.NotebookExecutionName,
		EditorID:              n.EditorID,
		ExecutionEngineID:     n.ExecutionEngine.ID,
		NotebookS3Location:    n.NotebookS3Location,
		Status:                n.Status,
		StartTime:             epoch(n.Start),
		EndTime:               epochPtr(n.End),
	}
}

// startNotebookExecution handles StartNotebookExecution.
func (h *Handler) startNotebookExecution(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *driver.StartNotebookExecutionInput) (any, error) {
		n, err := h.store.StartNotebookExecution(ctx, in)
		if err != nil {
			return nil, err
		}

		return startNotebookExecutionOutput{NotebookExecutionID: n.ID}, nil
	})
}

// describeNotebookExecution handles DescribeNotebookExecution.
func (h *Handler) describeNotebookExecution(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *notebookExecutionIDInput) (any, error) {
		n, err := h.store.DescribeNotebookExecution(ctx, deref(in.NotebookExecutionID))
		if err != nil {
			return nil, err
		}

		return describeNotebookExecutionOutput{NotebookExecution: notebookExecutionWire{
			NotebookExecutionID:       n.ID,
			Arn:                       n.ARN,
			Status:                    n.Status,
			StartTime:                 epoch(n.Start),
			EndTime:                   epochPtr(n.End),
			LastStateChangeReason:     n.LastReason,
			Tags:                      tagViews(n.Tags),
			NotebookExecutionSettings: n.NotebookExecutionSettings,
		}}, nil
	})
}

// stopNotebookExecution handles StopNotebookExecution.
func (h *Handler) stopNotebookExecution(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *notebookExecutionIDInput) (any, error) {
		return struct{}{}, h.store.StopNotebookExecution(ctx, deref(in.NotebookExecutionID))
	})
}

// listNotebookExecutions handles ListNotebookExecutions.
func (h *Handler) listNotebookExecutions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listNotebookExecutionsInput) (any, error) {
		executions, err := h.store.ListNotebookExecutions(ctx, driver.NotebookExecutionFilter{
			EditorID:          deref(in.EditorID),
			ExecutionEngineID: deref(in.ExecutionEngineID),
			Status:            in.Status,
			From:              epochToTime(in.From),
			To:                epochToTime(in.To),
		})
		if err != nil {
			return nil, err
		}

		items, marker, err := page(executions, in.Marker, newestFirst, func(n *notebookExecution) string { return n.ID })
		if err != nil {
			return nil, err
		}

		return listNotebookExecutionsOutput{NotebookExecutions: views(items, toNotebookSummaryWire), Marker: marker}, nil
	})
}
