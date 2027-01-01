package pubsub

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// ---------- IAM ----------
//
// Pub/Sub topics, subscriptions, snapshots and schemas expose the standard
// google.iam.v1 policy surface (getIamPolicy/setIamPolicy/testIamPermissions),
// which google_pubsub_*_iam_* Terraform resources depend on. Policies are
// stored per-resource and round-trip verbatim.
//
// setIamPolicy enforces the same etag optimistic-concurrency contract real
// Pub/Sub does: a request that carries an etag must match the resource's
// current one or the write is rejected (409 ABORTED) instead of silently
// clobbering a concurrent change; an empty etag is an unconditional write.

func (h *Handler) serveIam(w http.ResponseWriter, r *http.Request, resType, name, action string) {
	switch action {
	case verbGetIamPolicy:
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
			return
		}

		h.getIamPolicy(w, r, resType, name)
	case verbSetIamPolicy:
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
			return
		}

		h.setIamPolicy(w, r, resType, name)
	case verbTestIamPermissions:
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
			return
		}

		h.testIamPermissions(w, r, resType, name)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown IAM verb: "+action)
	}
}

func (h *Handler) getIamPolicy(w http.ResponseWriter, r *http.Request, resType, name string) {
	switch resType {
	case resTopics:
		pol, err := h.ps.GetTopicIAMPolicy(r.Context(), name)
		writePolicy(w, pol, err)
	case resSubscriptions:
		pol, err := h.ps.GetSubscriptionIAMPolicy(r.Context(), name)
		writePolicy(w, pol, err)
	case resSchemas:
		pol, err := h.ps.GetSchemaIAMPolicy(r.Context(), name)
		writePolicy(w, pol, err)
	default:
		pol, err := h.ps.GetSnapshotIAMPolicy(r.Context(), name)
		writePolicy(w, pol, err)
	}
}

func (h *Handler) setIamPolicy(w http.ResponseWriter, r *http.Request, resType, name string) {
	var req setIamPolicyRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	switch resType {
	case resTopics:
		pol, err := h.ps.SetTopicIAMPolicy(r.Context(), name, req.Policy.toDriver())
		writePolicy(w, pol, err)
	case resSubscriptions:
		pol, err := h.ps.SetSubscriptionIAMPolicy(r.Context(), name, req.Policy.toDriver())
		writePolicy(w, pol, err)
	case resSchemas:
		pol, err := h.ps.SetSchemaIAMPolicy(r.Context(), name, req.Policy.toDriver())
		writePolicy(w, pol, err)
	default:
		pol, err := h.ps.SetSnapshotIAMPolicy(r.Context(), name, req.Policy.toDriver())
		writePolicy(w, pol, err)
	}
}

func (p *iamPolicy) toDriver() *mqdriver.PubSubIAMPolicy {
	out := &mqdriver.PubSubIAMPolicy{Version: p.Version, Etag: p.Etag}
	for _, b := range p.Bindings {
		out.Bindings = append(out.Bindings, mqdriver.PubSubIAMBinding(b))
	}

	return out
}

func writePolicy(w http.ResponseWriter, pol *mqdriver.PubSubIAMPolicy, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	out := iamPolicy{Version: pol.Version, Etag: pol.Etag}
	for _, b := range pol.Bindings {
		out.Bindings = append(out.Bindings, iamBinding(b))
	}

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) testIamPermissions(w http.ResponseWriter, r *http.Request, resType, name string) {
	var req testIamPermissionsRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	err := h.resourceExists(r.Context(), resType, name)
	if cerrors.IsNotFound(err) {
		writeJSON(w, http.StatusOK, testIamPermissionsResponse{})
		return
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	// The emulator grants every requested permission (no policy enforcement on
	// the wire), so echo the request back as the held subset.
	writeJSON(w, http.StatusOK, testIamPermissionsResponse(req))
}

func (h *Handler) resourceExists(ctx context.Context, resType, name string) error {
	switch resType {
	case resTopics:
		_, err := h.ps.GetTopic(ctx, name)
		return err
	case resSubscriptions:
		_, err := h.ps.GetSubscription(ctx, name)
		return err
	case resSchemas:
		_, err := h.ps.GetSchema(ctx, name)
		return err
	default:
		_, err := h.ps.GetSnapshot(ctx, name)
		return err
	}
}
