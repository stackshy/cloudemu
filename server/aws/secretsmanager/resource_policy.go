package secretsmanager

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// getResourcePolicy returns the secret's ARN/Name and its resource policy (the
// ResourcePolicy field is omitted when none is set, which the SDK reads as "no
// policy"). Backing drivers without the policy surface report no policy.
func (h *Handler) getResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req secretIDRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	name := resolveSecretID(req.SecretID)

	pm, ok := h.secrets.(secretsdriver.SecretPolicies)
	if !ok {
		info, err := h.secrets.GetSecret(r.Context(), name)
		if err != nil {
			writeErr(w, err)
			return
		}

		wire.WriteJSON(w, getResourcePolicyResponse{ARN: info.ResourceID, Name: info.Name})

		return
	}

	info, policy, err := pm.GetResourcePolicy(r.Context(), name)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, getResourcePolicyResponse{ARN: info.ResourceID, Name: info.Name, ResourcePolicy: policy})
}

// putResourcePolicy attaches a JSON resource-based policy to the secret, the
// write path Terraform's aws_secretsmanager_secret_policy uses. A malformed
// policy is rejected as MalformedPolicyDocumentException; a public policy with
// BlockPublicPolicy set is rejected as PublicPolicyException.
func (h *Handler) putResourcePolicy(w http.ResponseWriter, r *http.Request) {
	pm, ok := h.secrets.(secretsdriver.SecretPolicies)
	if !ok {
		writeErr(w, errNotSupported)
		return
	}

	var req putResourcePolicyRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	put := pm.PutResourcePolicy
	if chk, ok := h.secrets.(secretsdriver.PolicyChecker); ok && req.BlockPublicPolicy {
		put = chk.PutResourcePolicyBlockingPublic
	}

	info, err := put(r.Context(), resolveSecretID(req.SecretID), req.ResourcePolicy)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, secretRefResponse{ARN: info.ResourceID, Name: info.Name})
}

// deleteResourcePolicy clears the secret's resource policy.
func (h *Handler) deleteResourcePolicy(w http.ResponseWriter, r *http.Request) {
	pm, ok := h.secrets.(secretsdriver.SecretPolicies)
	if !ok {
		writeErr(w, errNotSupported)
		return
	}

	respondSecretRef(w, r, pm.DeleteResourcePolicy)
}

// validateResourcePolicy checks a policy's JSON syntax and whether it grants
// broad access, without storing it. A malformed or public policy returns
// PolicyValidationPassed=false with the specific ValidationErrors.
func (h *Handler) validateResourcePolicy(w http.ResponseWriter, r *http.Request) {
	chk, ok := h.secrets.(secretsdriver.PolicyChecker)
	if !ok {
		writeErr(w, errNotSupported)
		return
	}

	var req validateResourcePolicyRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	findings, err := chk.ValidateResourcePolicy(r.Context(), req.ResourcePolicy)
	if err != nil {
		writeErr(w, err)
		return
	}

	var errs []validationErrorEntry
	for _, f := range findings {
		errs = append(errs, validationErrorEntry{CheckName: f.CheckName, ErrorMessage: f.Message})
	}

	wire.WriteJSON(w, validateResourcePolicyResponse{
		PolicyValidationPassed: len(errs) == 0,
		ValidationErrors:       errs,
	})
}
