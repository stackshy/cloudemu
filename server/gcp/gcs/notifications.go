package gcs

import (
	"context"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// eventContext is the context of a storage request. The object events the
// provider sends carry links with the caller's base URL, and count the delivery
// depth on: a function that writes back to its own trigger bucket comes in as a
// new request, so the depth crosses that hop in recursionguard.DepthHeader.
func eventContext(r *http.Request) context.Context {
	ctx := endpointctx.With(r.Context(), baseURL(r))
	if d, err := strconv.Atoi(r.Header.Get(recursionguard.DepthHeader)); err == nil && d > 0 {
		ctx = recursionguard.WithDepth(ctx, d)
	}

	return ctx
}

// notificationResource is the storage#notification JSON shape. The snake_case
// field names mirror the storage v1 API / Go storage SDK exactly.
type notificationResource struct {
	Kind             string            `json:"kind"`
	ID               string            `json:"id,omitempty"`
	Topic            string            `json:"topic,omitempty"`
	PayloadFormat    string            `json:"payload_format,omitempty"`
	EventTypes       []string          `json:"event_types,omitempty"`
	CustomAttributes map[string]string `json:"custom_attributes,omitempty"`
	ObjectNamePrefix string            `json:"object_name_prefix,omitempty"`
	Etag             string            `json:"etag,omitempty"`
	SelfLink         string            `json:"selfLink,omitempty"`
}

// notificationsListResponse is the storage#notifications list shape.
type notificationsListResponse struct {
	Kind  string                 `json:"kind"`
	Items []notificationResource `json:"items"`
}

// notificationCollection serves /b/{bucket}/notificationConfigs: POST inserts
// a config, GET lists them.
func (h *Handler) notificationCollection(w http.ResponseWriter, r *http.Request, bucket string) {
	if h.ext == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "notifications not supported"))
		return
	}

	if !h.bucketExists(r, bucket) {
		writeErr(w, cerrors.New(cerrors.NotFound, "bucket "+bucket+" not found"))
		return
	}

	switch r.Method {
	case http.MethodPost:
		h.createNotification(w, r, bucket)
	case http.MethodGet:
		h.listNotifications(w, r, bucket)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// notificationResourceOp serves /b/{bucket}/notificationConfigs/{id}: GET
// fetches a config, DELETE removes it.
func (h *Handler) notificationResourceOp(w http.ResponseWriter, r *http.Request, bucket, id string) {
	if h.ext == nil {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "notifications not supported"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getNotification(w, r, bucket, id)
	case http.MethodDelete:
		h.deleteNotification(w, r, bucket, id)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createNotification(w http.ResponseWriter, r *http.Request, bucket string) {
	var body notificationResource
	if !decodeJSON(w, r, &body) {
		return
	}

	cfg, err := h.ext.CreateNotificationConfig(r.Context(), bucket, &storagedriver.GCSNotificationConfig{
		Topic:            body.Topic,
		PayloadFormat:    body.PayloadFormat,
		EventTypes:       body.EventTypes,
		CustomAttributes: body.CustomAttributes,
		ObjectNamePrefix: body.ObjectNamePrefix,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, notificationView(r, bucket, &cfg))
}

func (h *Handler) listNotifications(w http.ResponseWriter, r *http.Request, bucket string) {
	cfgs, err := h.ext.ListNotificationConfigs(r.Context(), bucket)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := notificationsListResponse{Kind: "storage#notifications"}
	for i := range cfgs {
		out.Items = append(out.Items, notificationView(r, bucket, &cfgs[i]))
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) getNotification(w http.ResponseWriter, r *http.Request, bucket, id string) {
	cfg, err := h.ext.GetNotificationConfig(r.Context(), bucket, id)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, notificationView(r, bucket, &cfg))
}

func (h *Handler) deleteNotification(w http.ResponseWriter, r *http.Request, bucket, id string) {
	if err := h.ext.DeleteNotificationConfig(r.Context(), bucket, id); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// notificationView renders a stored config as the storage#notification wire
// shape, filling in the kind and selfLink.
func notificationView(r *http.Request, bucket string, cfg *storagedriver.GCSNotificationConfig) notificationResource {
	return notificationResource{
		Kind:             "storage#notification",
		ID:               cfg.ID,
		Topic:            cfg.Topic,
		PayloadFormat:    cfg.PayloadFormat,
		EventTypes:       cfg.EventTypes,
		CustomAttributes: cfg.CustomAttributes,
		ObjectNamePrefix: cfg.ObjectNamePrefix,
		Etag:             cfg.Etag,
		SelfLink:         selfLink(r, "/storage/v1/b/"+bucket+"/notificationConfigs/"+cfg.ID),
	}
}
