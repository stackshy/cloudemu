package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type getStudioSessionMappingOutput struct {
	SessionMapping sessionMappingDetailWire `json:"SessionMapping"`
}

// sessionMappingWire mirrors the SDK SessionMappingSummary.
type sessionMappingWire struct {
	StudioID         string   `json:"StudioId"`
	IdentityID       string   `json:"IdentityId,omitempty"`
	IdentityName     string   `json:"IdentityName,omitempty"`
	IdentityType     string   `json:"IdentityType"`
	SessionPolicyArn string   `json:"SessionPolicyArn"`
	CreationTime     *float64 `json:"CreationTime"`
}

// sessionMappingDetailWire mirrors the SDK SessionMappingDetail.
type sessionMappingDetailWire struct {
	sessionMappingWire
	LastModifiedTime *float64 `json:"LastModifiedTime"`
}

type listStudioSessionMappingsInput struct {
	StudioID     *string `json:"StudioId"`
	IdentityType string  `json:"IdentityType"`
	Marker       *string `json:"Marker"`
}

type listStudioSessionMappingsOutput struct {
	SessionMappings []sessionMappingWire `json:"SessionMappings"`
	Marker          string               `json:"Marker,omitempty"`
}

func toSessionMappingWire(m *studioSessionMapping) sessionMappingWire {
	return sessionMappingWire{
		StudioID:         m.StudioID,
		IdentityID:       m.IdentityID,
		IdentityName:     m.IdentityName,
		IdentityType:     m.IdentityType,
		SessionPolicyArn: m.SessionPolicyArn,
		CreationTime:     epoch(m.Created),
	}
}

// createStudioSessionMapping handles CreateStudioSessionMapping.
func (h *Handler) createStudioSessionMapping(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *studioSessionMappingInput) (any, error) {
		return struct{}{}, h.store.CreateStudioSessionMapping(ctx, in)
	})
}

// getStudioSessionMapping handles GetStudioSessionMapping.
func (h *Handler) getStudioSessionMapping(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *studioSessionMappingInput) (any, error) {
		m, err := h.store.GetStudioSessionMapping(ctx, in)
		if err != nil {
			return nil, err
		}

		return getStudioSessionMappingOutput{SessionMapping: sessionMappingDetailWire{
			sessionMappingWire: toSessionMappingWire(m),
			LastModifiedTime:   epoch(m.LastModified),
		}}, nil
	})
}

// updateStudioSessionMapping handles UpdateStudioSessionMapping.
func (h *Handler) updateStudioSessionMapping(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *studioSessionMappingInput) (any, error) {
		return struct{}{}, h.store.UpdateStudioSessionMapping(ctx, in)
	})
}

// deleteStudioSessionMapping handles DeleteStudioSessionMapping.
func (h *Handler) deleteStudioSessionMapping(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *studioSessionMappingInput) (any, error) {
		return struct{}{}, h.store.DeleteStudioSessionMapping(ctx, in)
	})
}

// listStudioSessionMappings handles ListStudioSessionMappings.
func (h *Handler) listStudioSessionMappings(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listStudioSessionMappingsInput) (any, error) {
		items, marker, err := h.store.ListStudioSessionMappings(ctx, driver.StudioSessionMappingFilter{
			StudioID: deref(in.StudioID), IdentityType: in.IdentityType, Marker: deref(in.Marker),
		})
		if err != nil {
			return nil, err
		}

		return listStudioSessionMappingsOutput{SessionMappings: views(items, toSessionMappingWire), Marker: marker}, nil
	})
}
