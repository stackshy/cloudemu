package resourceexplorer2

import (
	"context"
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

type includedProperty struct {
	Name string `json:"Name"`
}

func (h *Handler) createView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewName string            `json:"ViewName"`
		Tags     map[string]string `json:"Tags"`
		Filters  struct {
			FilterString string `json:"FilterString"`
		} `json:"Filters"`
		IncludedProperties []includedProperty `json:"IncludedProperties"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	v, err := h.rx.CreateView(r.Context(), driver.ViewInput{
		Name: req.ViewName, QueryString: req.Filters.FilterString, Included: propertyNames(req.IncludedProperties), Tags: req.Tags,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		keyView: viewToWire(v, h.accountID),
	})
}

func (h *Handler) deleteView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.rx.DeleteView(r.Context(), req.ViewArn); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyViewArn: req.ViewArn})
}

func (h *Handler) listViews(w http.ResponseWriter, r *http.Request) {
	arns, err := h.rx.ListViews(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{"Views": arns})
}

func (h *Handler) getView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	v, err := h.rx.GetView(r.Context(), req.ViewArn)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		keyView: viewToWire(v, h.accountID),
		keyTags: v.Tags,
	})
}

// viewQuery joins a view's FilterString with the request's query. Real
// Resource Explorer treats them as additive AND.
func (h *Handler) viewQuery(ctx context.Context, viewARN, query string) (string, error) {
	if viewARN == "" {
		return query, nil
	}

	v, err := h.rx.GetView(ctx, viewARN)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(v.QueryString + " " + query), nil
}

// getDefaultView returns the region's default view. With none the ViewArn is
// empty, which real Resource Explorer also returns.
func (h *Handler) getDefaultView(w http.ResponseWriter, r *http.Request) {
	arn, err := h.rx.GetDefaultView(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyViewArn: arn})
}

func viewToWire(v *driver.View, owner string) map[string]any {
	props := make([]map[string]any, 0, len(v.Included))
	for _, n := range v.Included {
		props = append(props, map[string]any{"Name": n})
	}

	return map[string]any{
		keyViewArn:           v.ARN,
		"ViewName":           v.Name,
		"Filters":            map[string]any{"FilterString": v.QueryString},
		"IncludedProperties": props,
		"LastUpdatedAt":      v.UpdatedAt.Format(time.RFC3339),
		"Owner":              owner,
		"Scope":              "arn:aws:iam::" + owner + ":root",
	}
}

func (h *Handler) associateDefaultView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.ViewArn == "" || len(req.ViewArn) > maxViewArnLen {
		awsjson.WriteCErr(w, errorTable(), cerrors.New(cerrors.InvalidArgument, "ViewArn must be 1 to 1011 characters"))
		return
	}

	if err := h.rx.AssociateDefaultView(r.Context(), req.ViewArn); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyViewArn: req.ViewArn})
}

func (h *Handler) disassociateDefaultView(w http.ResponseWriter, r *http.Request) {
	if err := h.rx.DisassociateDefaultView(r.Context()); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{})
}

func (h *Handler) updateView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
		Filters *struct {
			FilterString string `json:"FilterString"`
		} `json:"Filters"`
		IncludedProperties *[]includedProperty `json:"IncludedProperties"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if req.ViewArn == "" || len(req.ViewArn) > maxViewArnLen {
		awsjson.WriteCErr(w, errorTable(), cerrors.New(cerrors.InvalidArgument, "ViewArn must be 1 to 1011 characters"))
		return
	}

	var in driver.ViewUpdate
	if req.Filters != nil {
		in.QueryString = &req.Filters.FilterString
	}

	if req.IncludedProperties != nil {
		names := propertyNames(*req.IncludedProperties)
		in.Included = &names
	}

	v, err := h.rx.UpdateView(r.Context(), req.ViewArn, in)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyView: viewToWire(v, h.accountID)})
}

func propertyNames(in []includedProperty) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		out = append(out, p.Name)
	}

	return out
}
