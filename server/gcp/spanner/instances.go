package spanner

import (
	"context"
	"net/http"
	"strings"
	"time"

	sp "google.golang.org/api/spanner/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	spdriver "github.com/stackshy/cloudemu/v2/services/spanner/driver"
)

// formatTime renders t as RFC3339Nano; a zero time renders as the empty string.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}

	return t.UTC().Format(time.RFC3339Nano)
}

func toWireInstance(in *spdriver.Instance) *sp.Instance {
	return &sp.Instance{
		Name:            in.Name,
		Config:          in.Config,
		DisplayName:     in.DisplayName,
		NodeCount:       in.NodeCount,
		ProcessingUnits: in.ProcessingUnits,
		State:           in.State,
		Labels:          in.Labels,
		CreateTime:      formatTime(in.CreateTime),
		UpdateTime:      formatTime(in.UpdateTime),

		Edition:                   in.Edition,
		InstanceType:              in.InstanceType,
		DefaultBackupScheduleType: in.DefaultBackupScheduleType,
		AutoscalingConfig:         toWireAutoscaling(in.Autoscaling),
	}
}

func (h *Handler) serveInstanceCollection(w http.ResponseWriter, r *http.Request, project string) {
	switch r.Method {
	case http.MethodPost:
		h.createInstance(w, r, project)
	case http.MethodGet:
		h.listInstances(w, r, project)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) createInstance(w http.ResponseWriter, r *http.Request, project string) {
	var body sp.CreateInstanceRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	if body.InstanceId == "" {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "instanceId is required"))
		return
	}

	cfg := spdriver.CreateInstanceConfig{Name: instanceName(project, body.InstanceId)}

	if body.Instance != nil {
		cfg.Config = body.Instance.Config
		cfg.DisplayName = body.Instance.DisplayName
		cfg.NodeCount = body.Instance.NodeCount
		cfg.ProcessingUnits = body.Instance.ProcessingUnits
		cfg.Labels = body.Instance.Labels
		cfg.Edition = body.Instance.Edition
		cfg.InstanceType = body.Instance.InstanceType
		cfg.DefaultBackupScheduleType = body.Instance.DefaultBackupScheduleType
		cfg.Autoscaling = fromWireAutoscaling(body.Instance.AutoscalingConfig)
	}

	_, op, err := h.db.CreateInstance(r.Context(), cfg)
	writeOperation(w, op, err)
}

func (h *Handler) listInstances(w http.ResponseWriter, r *http.Request, project string) {
	instances, err := h.db.ListInstances(r.Context(), project)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, next, ok := paginate(w, r, mapWire(instances, toWireInstance), func(i *sp.Instance) string { return i.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, &sp.ListInstancesResponse{Instances: page, NextPageToken: next})
}

func (h *Handler) serveInstanceItem(w http.ResponseWriter, r *http.Request, name string) {
	h.serveItem(w, r, name, itemOps{
		lookup: func(ctx context.Context, resource string) error {
			_, err := h.db.GetInstance(ctx, resource)
			return err
		},
		get: h.getInstance, patch: h.patchInstance, remove: h.deleteInstance,
	})
}

func (h *Handler) getInstance(w http.ResponseWriter, r *http.Request, name string) {
	inst, err := h.db.GetInstance(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toWireInstance(inst))
}

func (h *Handler) patchInstance(w http.ResponseWriter, r *http.Request, name string) {
	var body sp.UpdateInstanceRequest
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	cfg := spdriver.UpdateInstanceConfig{FieldMask: normalizeMask(body.FieldMask)}

	if body.Instance != nil {
		cfg.DisplayName = body.Instance.DisplayName
		cfg.NodeCount = body.Instance.NodeCount
		cfg.ProcessingUnits = body.Instance.ProcessingUnits
		cfg.Labels = body.Instance.Labels
		cfg.Edition = body.Instance.Edition
		cfg.DefaultBackupScheduleType = body.Instance.DefaultBackupScheduleType
		cfg.Autoscaling = fromWireAutoscaling(body.Instance.AutoscalingConfig)
	}

	_, op, err := h.db.UpdateInstance(r.Context(), name, cfg)
	writeOperation(w, op, err)
}

func (h *Handler) deleteInstance(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.db.DeleteInstance(r.Context(), name); err != nil {
		writeErr(w, err)
		return
	}

	// Drops the instance policy and every database policy below it.
	gcpiam.DeletePolicies(r.Context(), h.iam, name)

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}

// normalizeMask splits a comma-separated field mask into lowercase, underscore-
// stripped tokens so "displayName", "display_name", and "displayname" all match.
func normalizeMask(mask string) []string {
	if mask == "" {
		return nil
	}

	parts := strings.Split(mask, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		tok := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(p)), "_", "")
		if tok != "" {
			out = append(out, tok)
		}
	}

	return out
}
