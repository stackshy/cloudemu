package pubsub

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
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
	pol := h.loadPolicy(r, resType, name)
	h.mu.RUnlock()

	if pol == nil {
		pol = &mqdriver.GCPPolicy{Version: 1, Etag: resourceiam.InitialEtag()}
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

	currentEtag := policyEtag(h.loadPolicy(r, resType, name))
	if req.Policy.Etag != "" && req.Policy.Etag != currentEtag {
		h.mu.Unlock()
		writeError(w, http.StatusConflict, reasonAborted,
			"there were concurrent policy changes; please retry the whole "+
				"read-modify-write with the new etag")

		return
	}

	pol.Etag = resourceiam.NextEtag(currentEtag)
	err := h.storePolicy(r, resType, name, &pol)

	h.mu.Unlock()

	if err != nil {
		writeErr(w, err)
		return
	}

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
	case resSnapshots, resSchemas:
		_, err := h.backendPolicy(r, resType, name)
		return err == nil
	default:
		return false
	}
}

// backendPolicy returns the policy of a snapshot or a schema, which the backend
// keeps, or nil when none was set.
func (h *Handler) backendPolicy(r *http.Request, resType, name string) (*mqdriver.GCPPolicy, error) {
	x, err := h.gcpExtras()
	if err != nil {
		return nil, err
	}

	if resType == resSchemas {
		return x.GetSchemaPolicy(r.Context(), name)
	}

	return x.GetSnapshotPolicy(r.Context(), name)
}

// loadPolicy returns the stored policy of the resource, or nil. The caller
// holds h.mu.
func (h *Handler) loadPolicy(r *http.Request, resType, name string) *mqdriver.GCPPolicy {
	switch resType {
	case resTopics:
		if ts, ok := h.topics[h.key(r, name)]; ok {
			return ts.iam
		}
	case resSubscriptions:
		if s, ok := h.subs[h.key(r, name)]; ok {
			return s.iam
		}
	case resSnapshots, resSchemas:
		// A resource deleted since the caller looked it up has no policy.
		if pol, err := h.backendPolicy(r, resType, name); err == nil {
			return pol
		}
	}

	return nil
}

// storePolicy persists the policy of the resource. The caller holds h.mu.
func (h *Handler) storePolicy(r *http.Request, resType, name string, pol *mqdriver.GCPPolicy) error {
	switch resType {
	case resTopics:
		h.topicLog(h.key(r, name)).iam = pol
	case resSubscriptions:
		if s, ok := h.subs[h.key(r, name)]; ok {
			s.iam = pol
		}
	case resSnapshots, resSchemas:
		x, err := h.gcpExtras()
		if err != nil {
			return err
		}

		if resType == resSchemas {
			return x.SetSchemaPolicy(r.Context(), name, pol)
		}

		return x.SetSnapshotPolicy(r.Context(), name, pol)
	}

	return nil
}

// policyEtag returns pol's etag, or the initial etag when no policy was set.
func policyEtag(pol *mqdriver.GCPPolicy) string {
	if pol != nil && pol.Etag != "" {
		return pol.Etag
	}

	return resourceiam.InitialEtag()
}
