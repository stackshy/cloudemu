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
