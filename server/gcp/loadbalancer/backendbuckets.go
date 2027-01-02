package loadbalancer

// Cloud CDN backend buckets (compute.backendBuckets): a global load-balancer
// backend that serves a Cloud Storage bucket, referenced from a url-map's
// defaultService / pathMatchers[].defaultService / pathRules[].service the same
// way a backend service is. Records live in the GCP provider's opaque resource
// store through the GCPBackendBucketStore optional capability, so every field
// the client sent round-trips and the record snapshots with the other LB
// resources.
//
// Surface: insert, get, list, patch (JSON merge patch), update (full replace),
// delete, setEdgeSecurityPolicy, addSignedUrlKey, deleteSignedUrlKey. Every
// mutation answers a DONE compute#operation
// polled at
// /compute/v1/projects/{p}/global/operations/{op}.

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	resourceBackendBuckets = lbdriver.GCPBackendBucketCollection

	// actionSetEdgeSecurityPolicy is the POST action that attaches (or, with an
	// empty securityPolicy, detaches) an edge security policy.
	actionSetEdgeSecurityPolicy = "setEdgeSecurityPolicy"

	fieldID                 = "id"
	fieldKind               = "kind"
	fieldName               = "name"
	fieldSelfLink           = "selfLink"
	fieldCreationTimestamp  = "creationTimestamp"
	fieldUsedBy             = "usedBy"
	fieldParams             = "params"
	fieldBucketName         = "bucketName"
	fieldEdgeSecurityPolicy = "edgeSecurityPolicy"

	opInsert = "insert"
	opPatch  = "patch"
	opUpdate = "update"
	opDelete = "delete"
)

// backendBucketOutputOnly are members a client may echo back from a get but the
// server owns: they are dropped from insert/patch/update bodies. params is
// input-only and never persisted; edgeSecurityPolicy is output-only and set
// solely through setEdgeSecurityPolicy.
//
//nolint:gochecknoglobals // immutable lookup table, not mutable state
var backendBucketOutputOnly = []string{
	fieldID, fieldKind, fieldSelfLink, fieldCreationTimestamp, fieldUsedBy, fieldParams, fieldEdgeSecurityPolicy,
}

// backendBucketStore returns the backend-bucket capability, or false when the
// backing driver does not implement it (non-GCP driver).
func (h *Handler) backendBucketStore() (lbdriver.GCPBackendBucketStore, bool) {
	s, ok := h.lb.(lbdriver.GCPBackendBucketStore)

	return s, ok
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeBackendBuckets(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	store, ok := h.backendBucketStore()
	if !ok || rp.Scope != gcprest.ScopeGlobal {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "backendBuckets are global only"))
		return
	}

	switch {
	case rp.ResourceName == "":
		h.routeBackendBucketCollection(w, r, rp, store)
	case rp.Action != "":
		h.backendBucketAction(w, r, rp, store)
	default:
		h.routeBackendBucketItem(w, r, rp, store)
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeBackendBucketCollection(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	store lbdriver.GCPBackendBucketStore,
) {
	switch r.Method {
	case http.MethodPost:
		insertBackendBucket(w, r, store)
	case http.MethodGet:
		listBackendBuckets(w, r, rp, store)
	default:
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeBackendBucketItem(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	store lbdriver.GCPBackendBucketStore,
) {
	switch r.Method {
	case http.MethodGet:
		getBackendBucket(w, r, rp, store)
	case http.MethodPatch:
		h.mutateBackendBucket(w, r, rp, store, true)
	case http.MethodPut:
		h.mutateBackendBucket(w, r, rp, store, false)
	case http.MethodDelete:
		h.deleteBackendBucket(w, r, rp, store)
	default:
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, gcprest.ReasonMethodNotAllowed, "method not allowed"))
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) backendBucketAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	store lbdriver.GCPBackendBucketStore,
) {
	if r.Method == http.MethodPost && isSignedURLKeyAction(rp.Action) {
		h.signedURLKey(w, r, rp)
		return
	}

	if r.Method != http.MethodPost || rp.Action != actionSetEdgeSecurityPolicy {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "backendBuckets."+rp.Action+" is not implemented"))

		return
	}

	var req struct {
		SecurityPolicy string `json:"securityPolicy"`
	}

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	// The emulator has no securityPolicies resource, so the reference is stored
	// as given; an empty reference detaches the policy.
	err := store.UpdateGCPBackendBucket(r.Context(), rp.ResourceName, func(res *lbdriver.GCPResource) error {
		body := deepCopyMap(res.Body)
		if req.SecurityPolicy == "" {
			delete(body, fieldEdgeSecurityPolicy)
		} else {
			body[fieldEdgeSecurityPolicy] = req.SecurityPolicy
		}

		res.Body = body

		return nil
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

func insertBackendBucket(w http.ResponseWriter, r *http.Request, store lbdriver.GCPBackendBucketStore) {
	var body map[string]any
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	name, _ := body["name"].(string)

	stripOutputOnly(body)
	stripClientKeyNames(body)
	applyBackendBucketDefaults(body)

	res := lbdriver.GCPResource{
		Name: name,
		ID:   numericID(resourceBackendBuckets + "/" + name),
		Body: body,
	}

	if err := store.InsertGCPBackendBucket(r.Context(), res); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// mutateBackendBucket serves backendBuckets.patch (merge=true, RFC 7386 JSON
// merge patch: only members present in the body change, nested objects such as
// cdnPolicy merge member-by-member, null removes) and backendBuckets.update
// (merge=false, full replace). The provider checks the merged result under the
// store lock, so a rejected change leaves the stored record untouched.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) mutateBackendBucket(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	store lbdriver.GCPBackendBucketStore, merge bool,
) {
	var body map[string]any
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	stripOutputOnly(body)
	stripClientKeyNames(body)

	// The GCS lookup happens outside the store lock; only a changed bucketName
	// needs it.
	bucket, _ := body[fieldBucketName].(string)
	if err := h.gce.CheckGCPStorageBucket(r.Context(), bucket); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	err := store.UpdateGCPBackendBucket(r.Context(), rp.ResourceName, func(res *lbdriver.GCPResource) error {
		next := nextBackendBucketBody(res.Body, body, merge)
		next["name"] = res.Name
		carryKeyNames(res.Body, next)

		res.Body = next

		return nil
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// nextBackendBucketBody computes the body a patch or update produces from the
// stored body, without touching the stored map.
func nextBackendBucketBody(stored, req map[string]any, merge bool) map[string]any {
	if merge {
		next := deepCopyMap(stored)
		mergePatch(next, req)
		dropTTLsForbiddenByMode(next, req)
		applyBackendBucketDefaults(next)

		return next
	}

	next := deepCopyMap(req)
	// edgeSecurityPolicy is output-only: a full replace keeps the attached policy.
	if policy, ok := stored[fieldEdgeSecurityPolicy]; ok {
		next[fieldEdgeSecurityPolicy] = policy
	}

	applyBackendBucketDefaults(next)

	return next
}

//nolint:gocritic // rp is a request-scoped value
func getBackendBucket(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, store lbdriver.GCPBackendBucketStore) {
	res, err := store.GetGCPBackendBucket(r.Context(), rp.ResourceName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, gcpResourceJSON(res, rp, hostOf(r)))
}

//nolint:gocritic // rp is a request-scoped value
func listBackendBuckets(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, store lbdriver.GCPBackendBucketStore) {
	items, err := store.ListGCPBackendBuckets(r.Context())
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeGCPResourceList(w, r, rp, items)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteBackendBucket(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	store lbdriver.GCPBackendBucketStore,
) {
	if err := h.gce.CheckGCPUnused(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := store.DeleteGCPBackendBucket(r.Context(), rp.ResourceName); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// stripOutputOnly drops server-owned members from a request body.
func stripOutputOnly(body map[string]any) {
	for _, k := range backendBucketOutputOnly {
		delete(body, k)
	}
}

// mergePatch applies an RFC 7386 JSON merge patch: objects merge recursively,
// a null member removes the target member, anything else (including arrays)
// replaces it.
func mergePatch(dst, patch map[string]any) {
	for k, v := range patch {
		if v == nil {
			delete(dst, k)
			continue
		}

		sub, isMap := v.(map[string]any)
		cur, curIsMap := dst[k].(map[string]any)

		if isMap && curIsMap {
			mergePatch(cur, sub)
			continue
		}

		dst[k] = deepCopyValue(v)
	}
}

// deepCopyMap copies a decoded JSON object so the copy shares no nested map or
// slice with the original.
func deepCopyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCopyValue(v)
	}

	return out
}

func deepCopyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return deepCopyMap(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = deepCopyValue(t[i])
		}

		return out
	default:
		return v
	}
}
