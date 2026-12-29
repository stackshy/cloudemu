package ecr

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

func (h *Handler) repoPolicyMgr() (crdriver.RepositoryPolicies, bool) {
	m, ok := h.registry.(crdriver.RepositoryPolicies)

	return m, ok
}

func (h *Handler) setRepositoryPolicy(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.repoPolicyMgr()
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "repository policies not supported"))
		return
	}

	var req struct {
		RepositoryName string `json:"repositoryName"`
		PolicyText     string `json:"policyText"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	registryID, policy, err := mgr.SetRepositoryPolicy(r.Context(), req.RepositoryName, req.PolicyText)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"registryId": registryID, "repositoryName": req.RepositoryName, "policyText": policy,
	})
}

func (h *Handler) getRepositoryPolicy(w http.ResponseWriter, r *http.Request) {
	// The provider tags a missing repository (RepositoryNotFoundException) and a
	// repository with no policy (RepositoryPolicyNotFoundException) with the
	// precise exception name, which writeErr surfaces.
	h.runRepoPolicyOp(w, r, crdriver.RepositoryPolicies.GetRepositoryPolicy)
}

func (h *Handler) deleteRepositoryPolicy(w http.ResponseWriter, r *http.Request) {
	// A repository with no policy is RepositoryPolicyNotFoundException, a missing
	// repository is RepositoryNotFoundException. Both are carried by the provider's
	// tagged error and surfaced by writeErr.
	h.runRepoPolicyOp(w, r, crdriver.RepositoryPolicies.DeleteRepositoryPolicy)
}

// runRepoPolicyOp runs a repository-name-only policy operation (get or delete)
// and writes the resulting registryId/policyText, sharing the manager guard,
// request decode, and error mapping between the two handlers.
func (h *Handler) runRepoPolicyOp(
	w http.ResponseWriter, r *http.Request,
	op func(crdriver.RepositoryPolicies, context.Context, string) (registryID, policy string, err error),
) {
	mgr, ok := h.repoPolicyMgr()
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "repository policies not supported"))
		return
	}

	var req struct {
		RepositoryName string `json:"repositoryName"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	registryID, policy, err := op(mgr, r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"registryId": registryID, "repositoryName": req.RepositoryName, "policyText": policy,
	})
}
