package aps

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// serveQueryLogging routes /workspaces/{id}/logging/query.
func (h *Handler) serveQueryLogging(w http.ResponseWriter, r *http.Request, workspaceID string) {
	switch r.Method {
	case http.MethodPost:
		h.writeQueryLogging(w, r, workspaceID, h.aps.CreateQueryLoggingConfiguration)
	case http.MethodPut:
		h.writeQueryLogging(w, r, workspaceID, h.aps.UpdateQueryLoggingConfiguration)
	case http.MethodGet:
		h.describeQueryLogging(w, r, workspaceID)
	case http.MethodDelete:
		h.deleteQueryLogging(w, r, workspaceID)
	default:
		methodNotAllowed(w)
	}
}

// writeQueryLogging serves create and update, which have the same shape.
func (*Handler) writeQueryLogging(w http.ResponseWriter, r *http.Request, workspaceID string,
	write func(context.Context, *driver.QueryLoggingConfigurationInput) (*driver.QueryLoggingConfiguration, error),
) {
	var req queryLoggingRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	cfg, err := write(ctx, &driver.QueryLoggingConfigurationInput{
		WorkspaceID: workspaceID,
		Destinations: mapSlice(req.Destinations, func(d *queryDestinationJSON) driver.QueryLoggingDestination {
			return driver.QueryLoggingDestination{
				LogGroupArn: d.CloudWatchLogs.LogGroupArn, QSPThreshold: d.Filters.QSPThreshold,
			}
		}),
		ClientToken: req.ClientToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, statusOnly(cfg.Status))
}

func (h *Handler) describeQueryLogging(w http.ResponseWriter, r *http.Request, workspaceID string) {
	cfg, err := h.aps.DescribeQueryLoggingConfiguration(r.Context(), workspaceID)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, map[string]queryLoggingJSON{"queryLoggingConfiguration": {
		Status:    statusJSON{StatusCode: cfg.Status},
		Workspace: workspaceID,
		Destinations: mapSlice(cfg.Destinations, func(d *driver.QueryLoggingDestination) queryDestinationJSON {
			return queryDestinationJSON{
				CloudWatchLogs: cloudWatchLogsJSON{LogGroupArn: d.LogGroupArn},
				Filters:        queryFiltersJSON{QSPThreshold: d.QSPThreshold},
			}
		}),
		CreatedAt:  epochOrNil(cfg.CreatedAt),
		ModifiedAt: epochOrNil(cfg.ModifiedAt),
	}})
}

func (h *Handler) deleteQueryLogging(w http.ResponseWriter, r *http.Request, workspaceID string) {
	if err := h.aps.DeleteQueryLoggingConfiguration(r.Context(), workspaceID); err != nil {
		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusAccepted)
}
