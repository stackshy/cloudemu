package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type listReleaseLabelsInput struct {
	Filters *struct {
		Prefix      *string `json:"Prefix"`
		Application *string `json:"Application"`
	} `json:"Filters"`
	MaxResults *int32  `json:"MaxResults"`
	NextToken  *string `json:"NextToken"`
}

type listReleaseLabelsOutput struct {
	ReleaseLabels []string `json:"ReleaseLabels"`
	NextToken     string   `json:"NextToken,omitempty"`
}

type listSupportedInstanceTypesInput struct {
	ReleaseLabel *string `json:"ReleaseLabel"`
	Marker       *string `json:"Marker"`
}

type listSupportedInstanceTypesOutput struct {
	SupportedInstanceTypes []driver.SupportedInstanceType `json:"SupportedInstanceTypes"`
	Marker                 string                         `json:"Marker,omitempty"`
}

// listReleaseLabels handles ListReleaseLabels.
func (h *Handler) listReleaseLabels(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listReleaseLabelsInput) (any, error) {
		f := driver.ReleaseLabelFilter{MaxResults: in.MaxResults, NextToken: deref(in.NextToken)}
		if in.Filters != nil {
			f.Prefix, f.Application = deref(in.Filters.Prefix), deref(in.Filters.Application)
		}

		labels, next, err := h.store.ListReleaseLabels(ctx, f)
		if err != nil {
			return nil, err
		}

		return listReleaseLabelsOutput{ReleaseLabels: labels, NextToken: next}, nil
	})
}

// listSupportedInstanceTypes handles ListSupportedInstanceTypes.
func (h *Handler) listSupportedInstanceTypes(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listSupportedInstanceTypesInput) (any, error) {
		types, marker, err := h.store.ListSupportedInstanceTypes(ctx, deref(in.ReleaseLabel), deref(in.Marker))
		if err != nil {
			return nil, err
		}

		return listSupportedInstanceTypesOutput{SupportedInstanceTypes: types, Marker: marker}, nil
	})
}
