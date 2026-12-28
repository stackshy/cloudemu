package aro

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/aro/driver"
)

// kubeadminPassword is the fixed kubeadmin password listAdminCredentials
// returns. The emulator does not check it.
const kubeadminPassword = "cloudemu-kubeadmin" //nolint:gosec // G101 false positive: a static emulator placeholder

func (h *Handler) createOrUpdateCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armOpenShiftCluster
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	in := driver.ClusterInput{
		Subscription:  rp.Subscription,
		ResourceGroup: rp.ResourceGroup,
		Name:          rp.ResourceName,
		Location:      body.Location,
		Tags:          fromPtrTags(body.Tags),
	}
	in.Version, in.APIServerVisibility = sentProfile(body.Properties)

	_, getErr := h.be.GetCluster(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	existed := getErr == nil

	cluster, err := h.be.CreateOrUpdateCluster(r.Context(), in)
	if err != nil {
		writeErr(w, err)

		return
	}

	// ARM PUT of a new resource returns 201 Created; an in-place update of an
	// existing one returns 200.
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}

	azurearm.WriteJSON(w, status, toARMCluster(cluster))
}

// sentProfile returns the OpenShift version and API server visibility a request
// body names, empty when absent.
func sentProfile(p *armOSProperties) (version, visibility string) {
	if p == nil {
		return "", ""
	}

	if p.ClusterProfile != nil {
		version = p.ClusterProfile.Version
	}

	if p.APIServerProfile != nil {
		visibility = p.APIServerProfile.Visibility
	}

	return version, visibility
}

func (h *Handler) updateCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armOpenShiftCluster
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	upd := driver.ClusterUpdate{Tags: fromPtrTags(body.Tags)}
	upd.Version, upd.APIServerVisibility = sentProfile(body.Properties)

	cluster, err := h.be.UpdateCluster(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, upd)
	if err != nil {
		writeErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMCluster(cluster))
}

func (h *Handler) getCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	cluster, err := h.be.GetCluster(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toARMCluster(cluster))
}

func (h *Handler) deleteCluster(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	// ARM DELETE is idempotent: a cluster that does not exist is a successful no-op.
	if err := h.be.DeleteCluster(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listClusters(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var clusters []driver.OpenShiftCluster
	if rp.ResourceGroup == "" {
		clusters = h.be.ListClusters(r.Context(), rp.Subscription)
	} else {
		clusters = h.be.ListClustersByResourceGroup(r.Context(), rp.Subscription, rp.ResourceGroup)
	}

	out := make([]armOpenShiftCluster, 0, len(clusters))
	for i := range clusters {
		out = append(out, toARMCluster(&clusters[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, armList[armOpenShiftCluster]{Value: out})
}

// listAdminCredentials returns the admin kubeconfig (base64-encoded by the
// []byte field), pointing at the cluster's OpenShift data plane when wired.
func (h *Handler) listAdminCredentials(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.be.GetCluster(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	kubeconfig := h.be.Kubeconfig(rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	azurearm.WriteJSON(w, http.StatusOK, armAdminKubeconfig{Kubeconfig: kubeconfig})
}

// listCredentials returns the kubeadmin username/password. cloudemu is
// unauthenticated, so the password is a stable placeholder — the credential
// exists so `az aro list-credentials` round-trips.
func (h *Handler) listCredentials(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.be.GetCluster(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, armCredentials{
		KubeadminUsername: "kubeadmin",
		KubeadminPassword: kubeadminPassword,
	})
}

// writeErr renders a provider error: a change to an immutable property is 400
// PropertyChangeNotAllowed (the ARO RP code); anything else maps as usual.
func writeErr(w http.ResponseWriter, err error) {
	azurearm.WriteCErrFrom(w, azurearm.Errors().With(wire.Table[azurearm.Entry]{Reasons: map[string]azurearm.Entry{
		driver.ReasonPropertyChangeNotAllowed: {Status: http.StatusBadRequest, Code: "PropertyChangeNotAllowed"},
	}}), err)
}
