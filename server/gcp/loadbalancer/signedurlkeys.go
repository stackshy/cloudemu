package loadbalancer

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Cloud CDN signed URL keys: backendBuckets and backendServices
// addSignedUrlKey (POST, body {keyName, keyValue}) and deleteSignedUrlKey
// (POST, ?keyName=). The key name is then listed under
// cdnPolicy.signedUrlKeyNames on a Get; the key value is write-only in GCP, so
// it is validated and dropped — never stored, never echoed.
const (
	actionAddSignedURLKey    = "addSignedUrlKey"
	actionDeleteSignedURLKey = "deleteSignedUrlKey"

	fieldSignedURLKeyNames = lbdriver.GCPSignedKeyNamesField

	// bsSignedURLKeysTag holds a backend service's signed URL key names apart
	// from its cdnPolicy tag, so a cdnPolicy patch cannot drop them.
	bsSignedURLKeysTag = lbdriver.GCPServiceSignedKeysTag
)

// signedURLKey serves addSignedUrlKey and deleteSignedUrlKey of a backend
// service or a backend bucket.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) signedURLKey(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	var err error

	if rp.Action == actionDeleteSignedURLKey {
		name := r.URL.Query().Get("keyName")
		if name == "" {
			gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonRequired, "Required parameter 'keyName' is missing."))
			return
		}

		err = h.gce.DeleteGCPSignedURLKey(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName, name)
	} else {
		var key lbdriver.GCPSignedURLKey
		if !gcprest.DecodeJSON(w, r, &key) {
			return
		}

		err = h.gce.AddGCPSignedURLKey(r.Context(), rp.ResourceType, scopeKeyOf(rp), rp.ResourceName, key)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// isSignedURLKeyAction reports whether action is add/deleteSignedUrlKey.
func isSignedURLKeyAction(action string) bool {
	return action == actionAddSignedURLKey || action == actionDeleteSignedURLKey
}

// bodyKeyNames reads cdnPolicy.signedUrlKeyNames from a decoded policy.
func bodyKeyNames(policy map[string]any) []string {
	raw, _ := policy[fieldSignedURLKeyNames].([]any)
	out := make([]string, 0, len(raw))

	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}

	return out
}

// setBodyKeyNames writes names as cdnPolicy.signedUrlKeyNames, removing the
// member when no key is left.
func setBodyKeyNames(policy map[string]any, names []string) {
	if len(names) == 0 {
		delete(policy, fieldSignedURLKeyNames)
		return
	}

	list := make([]any, 0, len(names))
	for _, n := range names {
		list = append(list, n)
	}

	policy[fieldSignedURLKeyNames] = list
}

// carryKeyNames keeps the stored signed URL key names across a patch or
// update body: they are output-only, set solely through add/deleteSignedUrlKey.
func carryKeyNames(stored, next map[string]any) {
	storedPolicy, _ := stored["cdnPolicy"].(map[string]any)
	names := bodyKeyNames(storedPolicy)

	nextPolicy, _ := next["cdnPolicy"].(map[string]any)
	if nextPolicy == nil {
		if len(names) == 0 {
			return
		}

		nextPolicy = map[string]any{}
		next["cdnPolicy"] = nextPolicy
	}

	setBodyKeyNames(nextPolicy, names)
}

// stripClientKeyNames drops a client-sent cdnPolicy.signedUrlKeyNames.
func stripClientKeyNames(body map[string]any) {
	if policy, ok := body["cdnPolicy"].(map[string]any); ok {
		delete(policy, fieldSignedURLKeyNames)
	}
}

// backendServiceKeyNames overlays a backend service's signed URL key names onto
// its response cdnPolicy.
func backendServiceKeyNames(tags map[string]string, resp *backendServiceResponse) {
	var names []string

	decodeJSONTag(tags, bsSignedURLKeysTag, &names)

	if len(names) == 0 {
		if resp.CdnPolicy != nil {
			resp.CdnPolicy.SignedURLKeyNames = nil
		}

		return
	}

	if resp.CdnPolicy == nil {
		resp.CdnPolicy = &cdnPolicy{}
	}

	resp.CdnPolicy.SignedURLKeyNames = names
}

// --- urlMaps.invalidateCache ---

const actionInvalidateCache = "invalidateCache"

// cacheInvalidationRule is the urlMaps.invalidateCache body.
type cacheInvalidationRule struct {
	Path      string   `json:"path"`
	Host      string   `json:"host,omitempty"`
	CacheTags []string `json:"cacheTags,omitempty"`
}

// invalidateURLMapCache serves urlMaps.invalidateCache: the url map must exist
// and the rule must name a path (starting with "/") or cache tags. The emulator
// caches nothing, so a valid request leaves the url map as it is.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) invalidateURLMapCache(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	store, ok := h.gcpStore()
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "load balancer driver has no GCP resource store"))
		return
	}

	var rule cacheInvalidationRule
	if !gcprest.DecodeJSON(w, r, &rule) {
		return
	}

	if err := h.gce.CheckGCPCachePath(r.Context(), rule.Path, rule.CacheTags); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	err := store.UpdateGCPResource(r.Context(), resourceURLMaps, scopeKeyOf(rp), rp.ResourceName, func(*lbdriver.GCPResource) {})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}
