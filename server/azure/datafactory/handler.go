// Package datafactory implements the Azure Data Factory
// (Microsoft.DataFactory/factories, api-version 2018-06-01) ARM REST API as a
// server.Handler. The real
// github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/datafactory/armdatafactory
// FactoriesClient, and the Terraform azurerm provider's azurerm_data_factory
// resource, configured with a custom endpoint, hit this handler the same way
// they hit management.azure.com, driving the shared datafactory driver.
//
// Microsoft.DataFactory is a distinct ARM provider namespace.
//
// Coverage:
//
//	PUT    .../factories/{name}   : Factories.CreateOrUpdate (sync 201/200)
//	GET    .../factories/{name}   : Factories.Get
//	PATCH  .../factories/{name}   : Factories.Update (tags + identity replace)
//	DELETE .../factories/{name}   : Factories.Delete (sync 200)
//	GET    .../factories          : Factories.ListByResourceGroup
//	GET    .../providers/Microsoft.DataFactory/factories : Factories.List
//	PUT/GET/DELETE .../factories/{name}/linkedservices/{ls} : LinkedServices
//	GET    .../factories/{name}/linkedservices : LinkedServices.ListByFactory
//	PUT/GET/DELETE .../factories/{name}/datasets/{ds} : Datasets
//	GET    .../factories/{name}/datasets : Datasets.ListByFactory
//	PUT/GET/DELETE .../factories/{name}/pipelines/{pl} : Pipelines
//	GET    .../factories/{name}/pipelines : Pipelines.ListByFactory
//
// identity is TOP-LEVEL and modeled explicitly (the server-wide echo only reaches
// the nested properties object); publicNetworkAccess is an explicit enum (the
// echo swallows an explicit zero); provisioningState/createTime/version are
// computed and stamped server-side. Every other property is preserved verbatim so
// deferred child surfaces (triggers, ...) stay round-trip-safe.
package datafactory

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dfdriver "github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

const (
	managedVNetSubResource    = "managedVirtualNetworks"
	linkedServicesSubResource = "linkedservices"
	datasetsSubResource       = "datasets"
	pipelinesSubResource      = "pipelines"
	subResourceMaxDepth       = 3
	operationsType            = "operations"
	operationsPath            = "providers/" + providerName + "/operations"
)

type emptyListResult struct {
	Value []any `json:"value"`
}

// Handler serves Microsoft.DataFactory/factories ARM requests against a Data
// Factory driver.
type Handler struct {
	df dfdriver.Factories
}

// New returns a Data Factory handler backed by df.
func New(df dfdriver.Factories) *Handler {
	return &Handler{df: df}
}

// claims accepts ARM URLs targeting Microsoft.DataFactory/factories. The
// provider namespace is disjoint from every other Azure handler.
func (*Handler) claims(r *http.Request) bool {
	if isOperationsPath(r.URL.Path) {
		return true
	}

	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		return false
	}

	return strings.EqualFold(rp.Provider, providerName) && strings.EqualFold(rp.ResourceType, factoriesType)
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, factoriesType, operationsType)
}

func isOperationsPath(urlPath string) bool {
	return strings.EqualFold(strings.Trim(urlPath, "/"), operationsPath)
}

// ServeHTTP routes on path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isOperationsPath(r.URL.Path) {
		h.serveOperations(w, r)

		return
	}

	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))
		return
	}

	if rp.ResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listFactories(w, r, &rp)

		return
	}

	// managedVirtualNetworks returns an empty list so Terraform can read/import
	// azurerm_data_factory cleanly; linkedservices, datasets and pipelines are
	// served below;
	// other child resource types remain deferred.
	if rp.SubResource != "" {
		h.serveSubResource(w, r, &rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateFactory(w, r, &rp)
	case http.MethodGet:
		h.getFactory(w, r, &rp)
	case http.MethodPatch:
		h.updateFactory(w, r, &rp)
	case http.MethodDelete:
		h.deleteFactory(w, r, &rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) serveSubResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch {
	case strings.EqualFold(rp.SubResource, managedVNetSubResource) && rp.SubResourceName == "":
		h.listManagedVirtualNetworks(w, r, rp)
	case strings.EqualFold(rp.SubResource, linkedServicesSubResource):
		h.serveLinkedServices(w, r, rp)
	case strings.EqualFold(rp.SubResource, datasetsSubResource):
		h.serveDatasets(w, r, rp)
	case strings.EqualFold(rp.SubResource, pipelinesSubResource):
		h.servePipelines(w, r, rp)
	default:
		writeSubResourceDeferred(w)
	}
}

func (h *Handler) listManagedVirtualNetworks(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	if _, err := h.df.GetFactory(r.Context(), rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, emptyListResult{Value: []any{}})
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}

// writeSubResourceDeferred rejects an addressable factory child resource (linked
// services, datasets, triggers, ...) the core control plane does not
// model yet.
func writeSubResourceDeferred(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "data factory sub-resource is not supported"))
}
