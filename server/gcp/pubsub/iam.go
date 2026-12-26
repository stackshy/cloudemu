package pubsub

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	resourceiamdriver "github.com/stackshy/cloudemu/v2/services/resourceiam/driver"
)

// ---------- IAM ----------
//
// Pub/Sub topics and subscriptions expose the standard google.iam.v1 policy
// surface (getIamPolicy/setIamPolicy/testIamPermissions), which
// google_pubsub_topic_iam_* / google_pubsub_subscription_iam_* Terraform
// resources depend on. Policies are stored per-resource and round-trip verbatim.
//
// setIamPolicy enforces the same etag optimistic-concurrency contract real
// Pub/Sub does: a request that carries an etag must match the resource's
// current one or the write is rejected (409 ABORTED) instead of silently
// clobbering a concurrent change; an empty etag is an unconditional write.
// reasonAborted mirrors server/gcp/iam's service-account-level policy conflict.
const reasonAborted = "ABORTED"

func (h *Handler) serveIam(w http.ResponseWriter, r *http.Request, resType, name, action string) {
	switch action {
	case verbGetIamPolicy:
		h.getIamPolicy(w, r, resType, name)
	case verbSetIamPolicy:
		h.setIamPolicy(w, r, resType, name)
	case verbTestIamPermissions:
		testIamPermissions(w, r)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown IAM verb: "+action)
	}
}

func (h *Handler) getIamPolicy(w http.ResponseWriter, r *http.Request, resType, name string) {
	if resType == resTopics {
		pol, err := h.ps.GetTopicIAMPolicy(r.Context(), name)
		writePolicy(w, pol, err)

		return
	}

	h.mu.RLock()
	slot := h.policySlot(resType, h.key(r, name))

	var pol *iamPolicy
	if slot != nil {
		pol = *slot
	}
	h.mu.RUnlock()

	if slot == nil {
		writeError(w, http.StatusNotFound, reasonNotFound, resType+" "+name+" not found")
		return
	}

	if pol == nil {
		pol = &iamPolicy{Version: 1, Etag: resourceiamdriver.InitialEtag()}
	}

	writeJSON(w, http.StatusOK, pol)
}

func (h *Handler) setIamPolicy(w http.ResponseWriter, r *http.Request, resType, name string) {
	if resType == resTopics {
		h.setTopicIamPolicy(w, r, name)
		return
	}

	var req setIamPolicyRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	pol := req.Policy
	if pol.Version == 0 {
		pol.Version = 1
	}

	// The etag check and the write are one step, so of two writers that read
	// the same policy one fails.
	h.mu.Lock()

	slot := h.policySlot(resType, h.key(r, name))
	if slot == nil {
		h.mu.Unlock()
		writeError(w, http.StatusNotFound, reasonNotFound, resType+" "+name+" not found")

		return
	}

	currentEtag := policyEtag(*slot)
	if req.Policy.Etag != "" && req.Policy.Etag != currentEtag {
		h.mu.Unlock()
		writeError(w, http.StatusConflict, reasonAborted,
			"there were concurrent policy changes; please retry the whole "+
				"read-modify-write with the new etag")

		return
	}

	pol.Etag = resourceiamdriver.NextEtag(currentEtag)
	*slot = &pol

	h.mu.Unlock()

	writeJSON(w, http.StatusOK, pol)
}

func (h *Handler) setTopicIamPolicy(w http.ResponseWriter, r *http.Request, name string) {
	var req setIamPolicyRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	in := &mqdriver.PubSubIAMPolicy{Version: req.Policy.Version, Etag: req.Policy.Etag}
	for _, b := range req.Policy.Bindings {
		in.Bindings = append(in.Bindings, mqdriver.PubSubIAMBinding(b))
	}

	pol, err := h.ps.SetTopicIAMPolicy(r.Context(), name, in)
	writePolicy(w, pol, err)
}

func writePolicy(w http.ResponseWriter, pol *mqdriver.PubSubIAMPolicy, err error) {
	if cerrors.ReasonOf(err) == mqdriver.PubSubEtagMismatch {
		writeError(w, http.StatusConflict, reasonAborted, cerrors.Message(err))
		return
	}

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

func testIamPermissions(w http.ResponseWriter, r *http.Request) {
	var req testIamPermissionsRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	// The emulator grants every requested permission (no policy enforcement on
	// the wire), so echo the request back as the held subset.
	writeJSON(w, http.StatusOK, testIamPermissionsResponse(req))
}

// policySlot is where a subscription or snapshot with store key key keeps its
// policy, nil when there is none of that name. The caller holds h.mu.
func (h *Handler) policySlot(resType, key string) **iamPolicy {
	switch resType {
	case resSubscriptions:
		if s, ok := h.subs[key]; ok {
			return &s.iam
		}
	case resSnapshots:
		if s, ok := h.snapshots[key]; ok {
			return &s.iam
		}
	}

	return nil
}

// policyEtag returns pol's etag, or the initial etag when no policy was set.
func policyEtag(pol *iamPolicy) string {
	if pol != nil && pol.Etag != "" {
		return pol.Etag
	}

	return resourceiamdriver.InitialEtag()
}
