// Package aro implements the Azure Red Hat OpenShift
// (Microsoft.RedHatOpenShift/openShiftClusters) ARM REST API as a
// server.Handler. Real armredhatopenshift clients configured with a custom
// endpoint hit this handler the same way they hit management.azure.com.
//
// Coverage (control plane):
//
//	PUT    .../providers/Microsoft.RedHatOpenShift/openShiftClusters/{name}                  — Create or update cluster
//	PATCH  .../providers/Microsoft.RedHatOpenShift/openShiftClusters/{name}                  — Update tags / version
//	GET    .../providers/Microsoft.RedHatOpenShift/openShiftClusters/{name}                  — Get cluster
//	DELETE .../providers/Microsoft.RedHatOpenShift/openShiftClusters/{name}                  — Delete cluster
//	GET    .../providers/Microsoft.RedHatOpenShift/openShiftClusters                         — List in resource group
//	GET    /subscriptions/{s}/providers/Microsoft.RedHatOpenShift/openShiftClusters          — List in subscription
//	POST   .../openShiftClusters/{name}/listAdminCredentials                                 — Admin kubeconfig
//	POST   .../openShiftClusters/{name}/listCredentials                                      — kubeadmin username/password
//
// When a shared kubernetes.APIServer is wired into the ARO provider, the
// kubeconfig returned by listAdminCredentials points at a real, OpenShift-
// flavored in-memory data plane, so `oc` operates end-to-end.
package aro

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/azure/aro"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/aro/driver"
)

const providerName = "Microsoft.RedHatOpenShift"

// maxActionDepth is the deepest path the handler routes:
// openShiftClusters/{name}/{action}.
const maxActionDepth = 2

// Handler serves Microsoft.RedHatOpenShift ARM requests against an ARO Backend.
type Handler struct {
	be driver.ARO
}

// New returns an ARO handler backed by be.
func New(be driver.ARO) *Handler {
	return &Handler{be: be}
}

// claims returns true for ARM Microsoft.RedHatOpenShift openShiftClusters
// paths and the locations/{location}/openShiftVersions list.
func (*Handler) claims(r *http.Request) bool {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok || !strings.EqualFold(rp.Provider, providerName) {
		return false
	}

	return strings.EqualFold(rp.ResourceType, resourceTypeOpenShiftClusters) ||
		isVersionsPath(&rp) || isRoleSetsPath(&rp)
}

// isVersionsPath reports whether rp is
// locations/{location}/openShiftVersions, the list az aro get-versions reads.
func isVersionsPath(rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(rp.ResourceType, "locations") &&
		rp.ResourceName != "" &&
		strings.EqualFold(rp.SubResource, "openShiftVersions")
}

// isRoleSetsPath reports whether rp is
// locations/{location}/platformWorkloadIdentityRoleSets.
func isRoleSetsPath(rp *azurearm.ResourcePath) bool {
	return strings.EqualFold(rp.ResourceType, "locations") &&
		rp.ResourceName != "" &&
		strings.EqualFold(rp.SubResource, "platformWorkloadIdentityRoleSets")
}

// Routes declares the ARM resource types the handler serves.
func (h *Handler) Routes() []server.Route {
	return server.ARMRoutes(providerName, h.claims, resourceTypeOpenShiftClusters, "locations")
}

// ServeHTTP routes the request by path shape and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rp, ok := azurearm.ParsePath(r.URL.Path)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "malformed ARM path"))

		return
	}

	if isVersionsPath(&rp) || isRoleSetsPath(&rp) {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		if isVersionsPath(&rp) {
			h.listVersions(w)
		} else {
			// No workload-identity role sets are emulated yet; the list
			// itself answers, empty, instead of 501.
			azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": []any{}})
		}

		return
	}

	if rp.ResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)

			return
		}

		h.listClusters(w, r, &rp)

		return
	}

	// A nested type or extension resource the handler does not route fails
	// closed (404 InvalidResourceType, 501 for an extension) and never reaches
	// the cluster.
	if azurearm.TooDeep(w, r, &rp, maxActionDepth) {
		return
	}

	switch {
	case strings.EqualFold(rp.SubResource, "listAdminCredentials"):
		h.postOnly(w, r, &rp, h.listAdminCredentials)
	case strings.EqualFold(rp.SubResource, "listCredentials"):
		h.postOnly(w, r, &rp, h.listCredentials)
	case rp.SubResource == "":
		h.serveCluster(w, r, &rp)
	default:
		azurearm.WriteUnknownType(w, r, &rp)
	}
}

func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateCluster(w, r, rp)
	case http.MethodPatch:
		h.updateCluster(w, r, rp)
	case http.MethodGet:
		h.getCluster(w, r, rp)
	case http.MethodDelete:
		h.deleteCluster(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// postOnly enforces POST for the credential-listing sub-resources.
func (*Handler) postOnly(
	w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
	fn func(http.ResponseWriter, *http.Request, *azurearm.ResourcePath),
) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)

		return
	}

	fn(w, r, rp)
}

// listVersions answers the OpenShift versions available for installation in
// a location, in the shape az aro get-versions reads.
func (*Handler) listVersions(w http.ResponseWriter) {
	type version struct {
		Version string `json:"version"`
	}

	value := make([]version, 0, len(aro.OpenShiftVersions))
	for _, v := range aro.OpenShiftVersions {
		value = append(value, version{Version: v})
	}

	azurearm.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

func writeMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
}
