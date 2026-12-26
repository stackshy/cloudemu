package pubsub

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
)

// ---------- IAM ----------
//
// Pub/Sub topics, subscriptions, snapshots and schemas expose the standard
// google.iam.v1 policy surface (getIamPolicy/setIamPolicy/testIamPermissions),
// which the google_pubsub_topic_iam_*, google_pubsub_subscription_iam_* and
// google_pubsub_schema_iam_* Terraform resources depend on. Policies are stored per-resource and round-trip verbatim.
//
// setIamPolicy enforces the same etag optimistic-concurrency contract real
// Pub/Sub does: a request that carries an etag must match the resource's
// current one or the write is rejected (409 ABORTED) instead of silently
// clobbering a concurrent change; an empty etag is an unconditional write.
// reasonAborted mirrors server/gcp/iam's service-account-level policy conflict.
const reasonAborted = "ABORTED"

func (h *Handler) serveIam(w http.ResponseWriter, r *http.Request, resType, name, action string) {
	method := http.MethodPost
	if action == verbGetIamPolicy {
		method = http.MethodGet
	}

	if r.Method != method {
		writeError(w, http.StatusMethodNotAllowed, reasonMethodNotAllowed, "method not allowed")
		return
	}

	switch action {
	case verbGetIamPolicy:
		h.getIamPolicy(w, r, resType, name)
	case verbSetIamPolicy:
		h.setIamPolicy(w, r, resType, name)
	case verbTestIamPermissions:
		h.testIamPermissions(w, r, resType, name)
	default:
		writeError(w, http.StatusNotFound, reasonNotFound, "unknown IAM verb: "+action)
	}
}

func (h *Handler) getIamPolicy(w http.ResponseWriter, r *http.Request, resType, name string) {
	if !h.resourceExists(r, resType, name) {
		writeError(w, http.StatusNotFound, reasonNotFound, resType+" "+name+" not found")
		return
	}

	h.mu.RLock()
	pol := h.loadPolicy(resType, h.key(r, name))
	h.mu.RUnlock()

	if pol == nil {
		pol = &iamPolicy{Version: 1, Etag: resourceiam.InitialEtag()}
	}

	writeJSON(w, http.StatusOK, pol)
}

func (h *Handler) setIamPolicy(w http.ResponseWriter, r *http.Request, resType, name string) {
	if !h.resourceExists(r, resType, name) {
		writeError(w, http.StatusNotFound, reasonNotFound, resType+" "+name+" not found")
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

	// The etag precondition check and the write happen atomically under one
	// h.mu.Lock() (read-compare-write in a single critical section), so
	// concurrent setIamPolicy calls that all read the same starting etag
	// can't all "win" the way a separate getIamPolicy-then-setIamPolicy pair
	// here would allow (a lost update), mirrors providers/gcp/gcs's
	// CompareAndSetBucketIAMPolicy for bucket IAM (#1014).
	h.mu.Lock()

	key := h.key(r, name)
	currentEtag := policyEtag(h.loadPolicy(resType, key))
	if req.Policy.Etag != "" && req.Policy.Etag != currentEtag {
		h.mu.Unlock()
		writeError(w, http.StatusConflict, reasonAborted,
			"there were concurrent policy changes; please retry the whole "+
				"read-modify-write with the new etag")

		return
	}

	pol.Etag = resourceiam.NextEtag(currentEtag)
	h.storePolicy(resType, key, &pol)

	h.mu.Unlock()

	writeJSON(w, http.StatusOK, pol)
}

// testIamPermissions reports the permissions held on the resource. One that does
// not exist grants none, which is an empty set rather than a NOT_FOUND.
func (h *Handler) testIamPermissions(w http.ResponseWriter, r *http.Request, resType, name string) {
	var req testIamPermissionsRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if !h.resourceExists(r, resType, name) {
		writeJSON(w, http.StatusOK, testIamPermissionsResponse{})
		return
	}

	// The emulator grants every requested permission (no policy enforcement on
	// the wire), so echo the request back as the held subset.
	writeJSON(w, http.StatusOK, testIamPermissionsResponse(req))
}

func (h *Handler) resourceExists(r *http.Request, resType, name string) bool {
	switch resType {
	case resTopics:
		_, err := h.findQueueByName(r, name)
		return err == nil
	case resSubscriptions:
		h.mu.RLock()
		_, ok := h.subs[h.key(r, name)]
		h.mu.RUnlock()

		return ok
	case resSnapshots:
		h.mu.RLock()
		_, ok := h.snapshots[h.key(r, name)]
		h.mu.RUnlock()

		return ok
	case resSchemas:
		h.mu.RLock()
		_, ok := h.schemas[h.key(r, name)]
		h.mu.RUnlock()

		return ok
	default:
		return false
	}
}

// loadPolicy returns the stored policy for the resource with store key name, or nil. The caller holds h.mu.
func (h *Handler) loadPolicy(resType, name string) *iamPolicy {
	switch resType {
	case resTopics:
		if ts, ok := h.topics[name]; ok {
			return ts.iam
		}
	case resSubscriptions:
		if s, ok := h.subs[name]; ok {
			return s.iam
		}
	case resSnapshots:
		if s, ok := h.snapshots[name]; ok {
			return s.iam
		}
	case resSchemas:
		if s, ok := h.schemas[name]; ok {
			return s.iam
		}
	}

	return nil
}

// storePolicy persists the policy of the resource with store key name. The caller holds h.mu.
func (h *Handler) storePolicy(resType, name string, pol *iamPolicy) {
	switch resType {
	case resTopics:
		h.topicLog(name).iam = pol
	case resSubscriptions:
		if s, ok := h.subs[name]; ok {
			s.iam = pol
		}
	case resSnapshots:
		if s, ok := h.snapshots[name]; ok {
			s.iam = pol
		}
	case resSchemas:
		if s, ok := h.schemas[name]; ok {
			s.iam = pol
		}
	}
}

// policyEtag returns pol's etag, or the initial etag when no policy was set.
func policyEtag(pol *iamPolicy) string {
	if pol != nil && pol.Etag != "" {
		return pol.Etag
	}

	return resourceiam.InitialEtag()
}
