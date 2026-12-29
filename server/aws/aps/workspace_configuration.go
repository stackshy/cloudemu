package aps

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// serveConfiguration routes /workspaces/{id}/configuration.
func (h *Handler) serveConfiguration(w http.ResponseWriter, r *http.Request, workspaceID string) {
	switch r.Method {
	case http.MethodGet:
		h.describeWorkspaceConfiguration(w, r, workspaceID)
	case http.MethodPatch:
		h.updateWorkspaceConfiguration(w, r, workspaceID)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) describeWorkspaceConfiguration(w http.ResponseWriter, r *http.Request, workspaceID string) {
	cfg, err := h.aps.DescribeWorkspaceConfiguration(r.Context(), workspaceID)
	if err != nil {
		writeErr(w, err)

		return
	}

	limits := make([]labelSetJSON, len(cfg.LimitsPerLabelSet))
	for i, l := range cfg.LimitsPerLabelSet {
		limits[i] = labelSetJSON{LabelSet: l.LabelSet, Limits: labelSetLimitsJSON{MaxSeries: l.MaxSeries}}

		// labelSet is a required member, also for the default bucket.
		if l.LabelSet == nil {
			limits[i].LabelSet = map[string]string{}
		}
	}

	writeJSON(w, http.StatusOK, map[string]workspaceConfigurationJSON{"workspaceConfiguration": {
		Status:                        statusJSON{StatusCode: cfg.Status},
		RetentionPeriodInDays:         cfg.RetentionPeriodInDays,
		OutOfOrderTimeWindowInSeconds: cfg.OutOfOrderTimeWindowInSeconds,
		RuleQueryOffsetInSeconds:      cfg.RuleQueryOffsetInSeconds,
		LimitsPerLabelSet:             limits,
	}})
}

func (h *Handler) updateWorkspaceConfiguration(w http.ResponseWriter, r *http.Request, workspaceID string) {
	var req workspaceConfigurationRequest

	ctx, ok := decodeBody(w, r, &req)
	if !ok {
		return
	}

	cfg, err := h.aps.UpdateWorkspaceConfiguration(ctx, &driver.UpdateWorkspaceConfigurationInput{
		WorkspaceID:                   workspaceID,
		RetentionPeriodInDays:         req.RetentionPeriodInDays,
		OutOfOrderTimeWindowInSeconds: req.OutOfOrderTimeWindowInSeconds,
		RuleQueryOffsetInSeconds:      req.RuleQueryOffsetInSeconds,
		LimitsPerLabelSet: mapSlice(req.LimitsPerLabelSet, func(l *labelSetJSON) driver.LabelSetLimit {
			return driver.LabelSetLimit{LabelSet: l.LabelSet, MaxSeries: l.Limits.MaxSeries}
		}),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusAccepted, statusOnly(cfg.Status))
}
