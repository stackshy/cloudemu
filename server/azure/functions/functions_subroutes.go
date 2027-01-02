package functions

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// serveFunctions routes the deployed-function sub-tree: the functions
// collection, a single function (get/create/delete), and its keys.
//
//nolint:gocritic // rp travels the dispatch chain once per request.
func (*Handler) serveFunctions(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps,
) {
	switch {
	case rp.SubResourceName == "":
		listFunctions(w, r, rp, store)
	case strings.EqualFold(rp.SubResourceAction, actionListKeys):
		listFunctionKeys(w, r, rp, store)
	case rp.SubResourceAction == "":
		serveFunctionResource(w, r, rp, store)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported function route"))
	}
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func serveFunctionResource(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps,
) {
	switch r.Method {
	case http.MethodGet:
		getFunction(w, r, rp, store)
	case http.MethodPut:
		createFunction(w, r, rp, store)
	case http.MethodDelete:
		deleteFunction(w, r, rp, store)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func listFunctions(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	if r.Method != http.MethodGet {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
		return
	}

	fns, err := store.ListSiteFunctions(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]functionEnvelope, 0, len(fns))
	for i := range fns {
		out = append(out, toFunctionEnvelope(rp, &fns[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, functionEnvelopeCollection{Value: out})
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func getFunction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	fn, err := store.GetSiteFunction(r.Context(), rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toFunctionEnvelope(rp, fn))
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func createFunction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBytes)

	var req createFunctionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return
	}

	fn, created, err := store.CreateSiteFunction(r.Context(), rp.ResourceName, sdrv.SiteFunction{
		Name:       rp.SubResourceName,
		Config:     req.Properties.Config,
		Language:   req.Properties.Language,
		IsDisabled: req.Properties.IsDisabled,
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// 201 only when the function was newly created; a re-PUT that updates an
	// existing function answers 200 (and keeps its keys, per CreateSiteFunction).
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toFunctionEnvelope(rp, fn))
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func deleteFunction(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	if err := store.DeleteSiteFunction(r.Context(), rp.ResourceName, rp.SubResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func listFunctionKeys(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	if r.Method != http.MethodPost {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "listkeys requires POST"))
		return
	}

	keys, err := store.FunctionKeys(r.Context(), rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, stringDictionary{
		ID:         siteID(rp) + "/functions/" + rp.SubResourceName + "/keys",
		Name:       rp.SubResourceName,
		Type:       functionResourceType,
		Properties: nonNilMap(keys),
	})
}
