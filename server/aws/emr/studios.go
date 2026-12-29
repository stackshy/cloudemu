package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type studioIDInput struct {
	StudioID *string `json:"StudioId"`
}

type createStudioOutput struct {
	StudioID string `json:"StudioId"`
	URL      string `json:"Url"`
}

type describeStudioOutput struct {
	Studio studioWire `json:"Studio"`
}

// studioWire mirrors the SDK Studio.
type studioWire struct {
	StudioID     string    `json:"StudioId"`
	StudioArn    string    `json:"StudioArn"`
	URL          string    `json:"Url"`
	CreationTime *float64  `json:"CreationTime"`
	Tags         []tagWire `json:"Tags,omitempty"`
	driver.CreateStudioSettings
}

type listStudiosOutput struct {
	Studios []studioSummaryWire `json:"Studios"`
	Marker  string              `json:"Marker,omitempty"`
}

// studioSummaryWire mirrors the SDK StudioSummary.
type studioSummaryWire struct {
	StudioID     string   `json:"StudioId"`
	Name         string   `json:"Name"`
	Description  string   `json:"Description,omitempty"`
	AuthMode     string   `json:"AuthMode"`
	VpcID        string   `json:"VpcId"`
	URL          string   `json:"Url"`
	CreationTime *float64 `json:"CreationTime"`
}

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

func tagViews(in []driver.Tag) []tagWire {
	return views(in, func(t driver.Tag) tagWire { return tagWire{Key: t.Key, Value: t.Value} })
}

func toStudioSummaryWire(s *studio) studioSummaryWire {
	return studioSummaryWire{
		StudioID:     s.ID,
		Name:         s.Name,
		Description:  s.Description,
		AuthMode:     s.AuthMode,
		VpcID:        s.VpcID,
		URL:          s.URL,
		CreationTime: epoch(s.Created),
	}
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

// createStudio handles CreateStudio.
func (h *Handler) createStudio(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *driver.CreateStudioInput) (any, error) {
		s, err := h.store.CreateStudio(ctx, in)
		if err != nil {
			return nil, err
		}

		return createStudioOutput{StudioID: s.ID, URL: s.URL}, nil
	})
}

// describeStudio handles DescribeStudio.
func (h *Handler) describeStudio(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *studioIDInput) (any, error) {
		s, err := h.store.DescribeStudio(ctx, deref(in.StudioID))
		if err != nil {
			return nil, err
		}

		return describeStudioOutput{Studio: studioWire{
			StudioID:             s.ID,
			StudioArn:            s.ARN,
			URL:                  s.URL,
			CreationTime:         epoch(s.Created),
			Tags:                 tagViews(s.Tags),
			CreateStudioSettings: s.CreateStudioSettings,
		}}, nil
	})
}

// updateStudio handles UpdateStudio.
func (h *Handler) updateStudio(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *driver.UpdateStudioInput) (any, error) {
		return struct{}{}, h.store.UpdateStudio(ctx, in)
	})
}

// deleteStudio handles DeleteStudio.
func (h *Handler) deleteStudio(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *studioIDInput) (any, error) {
		return struct{}{}, h.store.DeleteStudio(ctx, deref(in.StudioID))
	})
}

// listStudios handles ListStudios.
func (h *Handler) listStudios(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *markerInput) (any, error) {
		studios, err := h.store.ListStudios(ctx)
		if err != nil {
			return nil, err
		}

		items, marker, err := page(studios, in.Marker, listOrder, func(s *studio) string { return s.ID })
		if err != nil {
			return nil, err
		}

		return listStudiosOutput{Studios: views(items, toStudioSummaryWire), Marker: marker}, nil
	})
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
		mappings, err := h.store.ListStudioSessionMappings(ctx, deref(in.StudioID), in.IdentityType)
		if err != nil {
			return nil, err
		}

		items, marker, err := page(mappings, in.Marker, listOrder, func(m *studioSessionMapping) string {
			return m.StudioID + "/" + m.IdentityType + "/" + m.IdentityID + "/" + m.IdentityName
		})
		if err != nil {
			return nil, err
		}

		return listStudioSessionMappingsOutput{SessionMappings: views(items, toSessionMappingWire), Marker: marker}, nil
	})
}
