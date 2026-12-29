package emr

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// maxReleaseLabels is the largest, and default, ListReleaseLabels page.
const maxReleaseLabels = 100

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
		size := maxReleaseLabels

		if in.MaxResults != nil {
			size = int(*in.MaxResults)
			if size < 1 || size > maxReleaseLabels {
				return nil, cerrors.NewReason(cerrors.InvalidArgument, driver.ExValidation, "MaxResults must be between 1 and 100.")
			}
		}

		var f driver.ReleaseLabelFilter
		if in.Filters != nil {
			f = driver.ReleaseLabelFilter{Prefix: deref(in.Filters.Prefix), Application: deref(in.Filters.Application)}
		}

		all, err := h.store.ListReleaseLabels(ctx, f)
		if err != nil {
			return nil, err
		}

		labels, next, err := pageOf(all, in.NextToken, size, listOrder,
			func(l string) string { return l })
		if err != nil {
			return nil, err
		}

		return listReleaseLabelsOutput{ReleaseLabels: labels, NextToken: next}, nil
	})
}

// listSupportedInstanceTypes handles ListSupportedInstanceTypes.
func (h *Handler) listSupportedInstanceTypes(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listSupportedInstanceTypesInput) (any, error) {
		types, err := h.store.ListSupportedInstanceTypes(ctx, deref(in.ReleaseLabel))
		if err != nil {
			return nil, err
		}

		items, marker, err := page(types, in.Marker, listOrder, instanceTypeName)
		if err != nil {
			return nil, err
		}

		return listSupportedInstanceTypesOutput{SupportedInstanceTypes: items, Marker: marker}, nil
	})
}

//nolint:gocritic // the page key function takes the element by value.
func instanceTypeName(t driver.SupportedInstanceType) string { return t.Type }
