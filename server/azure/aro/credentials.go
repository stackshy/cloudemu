package aro

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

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

// listCredentials returns the kubeadmin username and password, which `oc login`
// takes.
func (h *Handler) listCredentials(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	c, err := h.be.Credentials(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)

		return
	}

	azurearm.WriteJSON(w, http.StatusOK, armCredentials{KubeadminUsername: c.Username, KubeadminPassword: c.Password})
}
