package loadbalancer

// Backend service fields the driver's target group cannot model. Scalars keep
// their own tags (operations.go). Every other member the client sent is kept as
// one JSON object and re-emitted, so logConfig, iap, localityLbPolicy and the
// rest round-trip. Cloud Armor policies are attached with their own verbs.

import (
	"context"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	providerlb "github.com/stackshy/cloudemu/v2/providers/gcp/loadbalancer"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	bsExtraTag          = "cloudemu:gcpBsExtra"
	bsSecurityPolicyTag = "cloudemu:gcpBsSecurityPolicy"
	bsEdgePolicyTag     = "cloudemu:gcpBsEdgeSecurityPolicy"

	actionSetSecurityPolicy = "setSecurityPolicy"

	fieldSecurityPolicy = "securityPolicy"
	fieldBackends       = "backends"
	fieldHealthChecks   = "healthChecks"
	fieldDescription    = "description"
	fieldCdnPolicy      = "cdnPolicy"
	fieldFingerprint    = "fingerprint"
	fieldNetwork        = "network"
	fieldRegion         = "region"
)

// bsTaggedMembers are kept in their own tags or owned by the server, so they
// are left out of the extras object.
func bsTaggedMembers() map[string]bool {
	return map[string]bool{
		"name": true, fieldDescription: true, "protocol": true, "port": true, "portName": true,
		fieldHealthChecks: true, "loadBalancingScheme": true, "sessionAffinity": true, "timeoutSec": true,
		"enableCDN": true, fieldFingerprint: true, fieldNetwork: true, fieldRegion: true,
		fieldID: true, fieldKind: true, fieldSelfLink: true, fieldCreationTimestamp: true, fieldUsedBy: true,
		fieldSecurityPolicy: true, fieldEdgeSecurityPolicy: true,
	}
}

// decodeWithRaw decodes a request body both into typed and into the raw map
// that records which members were sent. The raw map is validated by the
// provider's name and enum rules.
func (h *Handler) decodeWithRaw(w http.ResponseWriter, r *http.Request, collection string, insert bool,
	typed any,
) (map[string]any, bool) {
	raw := map[string]any{}
	if !gcprest.DecodeJSON(w, r, &raw) {
		return nil, false
	}

	b, err := json.Marshal(raw)
	if err == nil {
		err = json.Unmarshal(b, typed)
	}

	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "Invalid JSON payload received.")
		return nil, false
	}

	if v, ok := h.lb.(lbdriver.GCPBodyValidator); ok {
		if err := v.ValidateGCPBody(r.Context(), collection, raw, insert); err != nil {
			gcprest.WriteCErr(w, err)
			return nil, false
		}
	}

	return raw, true
}

func isEmptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case []any:
		return len(t) == 0
	case map[string]any:
		return len(t) == 0
	}

	return false
}

// mergeBackendServiceExtras applies the unmodelled members of raw to the extras
// tag with JSON merge patch rules. A member sent empty is cleared, including
// the tagged ones a patch can clear.
func mergeBackendServiceExtras(tags map[string]string, raw map[string]any) {
	extras := map[string]any{}
	decodeJSONTag(tags, bsExtraTag, &extras)

	skip := bsTaggedMembers()
	patch := map[string]any{}

	for k, v := range raw {
		switch {
		case skip[k]:
		case isEmptyValue(v):
			delete(extras, k)
		default:
			patch[k] = v
		}
	}

	if cdn, ok := patch[fieldCdnPolicy].(map[string]any); ok {
		// Output only: the key names are managed by add/deleteSignedUrlKey.
		delete(cdn, "signedUrlKeyNames")
	}

	dropUnsentSecrets(patch)
	mergePatch(extras, patch)
	clearSentEmpty(tags, raw)

	delete(tags, bsExtraTag)

	if len(extras) > 0 {
		encodeJSONTag(tags, bsExtraTag, extras)
	}
}

func clearSentEmpty(tags map[string]string, raw map[string]any) {
	for member, tag := range map[string]string{
		fieldHealthChecks: bsHealthChecksTag, fieldBackends: bsBackendsTag, fieldDescription: bsDescriptionTag,
	} {
		if v, sent := raw[member]; sent && isEmptyValue(v) {
			delete(tags, tag)
		}
	}
}

// toMap turns a typed response into its wire object.
func toMap(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	out := map[string]any{}
	err = json.Unmarshal(b, &out)

	return out, err
}

// backendServiceJSON renders a backend service with its extra members.
//
//nolint:gocritic // rp is a request-scoped value
func backendServiceJSON(tg *lbdriver.TargetGroupInfo, rp gcprest.ResourcePath, host string) map[string]any {
	out, err := toMap(toBackendServiceResponse(tg, rp, host))
	if err != nil {
		return map[string]any{}
	}

	extras := map[string]any{}
	decodeJSONTag(tg.Tags, bsExtraTag, &extras)
	mergePatch(out, extras)
	redactSecrets(out)

	if p := tg.Tags[bsSecurityPolicyTag]; p != "" {
		out[fieldSecurityPolicy] = p
	}

	if p := tg.Tags[bsEdgePolicyTag]; p != "" {
		out[fieldEdgeSecurityPolicy] = p
	}

	return out
}

// updateBackendService serves compute.backendServices.update (PUT): a full
// replace of the writable fields. Identity, the immutable network and scheme,
// signed URL keys and attached security policies are kept.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) updateBackendService(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.writeBackendServiceChange(w, r, rp, opUpdate, replaceBackendService)
}

// replaceBackendService is applyBackendServicePatch for a full replace.
func replaceBackendService(tg *lbdriver.TargetGroupInfo, req *backendServiceRequest, raw map[string]any) bool {
	if req.Fingerprint != "" && !providerlb.SameFingerprint(req.Fingerprint, generationFingerprint(tg.Name, tg.Tags, bsGenerationTag)) {
		return true
	}

	tags := backendServiceTags(req)

	for _, keep := range []string{
		bsCreationTag, bsNameTag, bsScopeTag, bsNetworkTag, bsSchemeTag, bsGenerationTag,
		bsSignedURLKeysTag, bsSecurityPolicyTag, bsEdgePolicyTag,
	} {
		if v := tg.Tags[keep]; v != "" {
			tags[keep] = v
		}
	}

	mergeBackendServiceExtras(tags, raw)
	keepStoredSecrets(tags, tg.Tags)
	bumpGeneration(tags, bsGenerationTag)

	tg.Tags, tg.Protocol, tg.Port = tags, req.Protocol, req.Port

	return false
}

// setBackendServicePolicy serves setSecurityPolicy and setEdgeSecurityPolicy on
// a backend service. An empty reference detaches the policy.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) setBackendServicePolicy(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	patcher, ok := h.lb.(lbdriver.GCPBackendServicePatcher)
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "load balancer driver cannot patch backend services")
		return
	}

	var req struct {
		SecurityPolicy string `json:"securityPolicy"`
	}

	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	tag, wantType := bsSecurityPolicyTag, "CLOUD_ARMOR"
	if rp.Action == actionSetEdgeSecurityPolicy {
		tag, wantType = bsEdgePolicyTag, "CLOUD_ARMOR_EDGE"
	}

	if err := h.requireSecurityPolicy(r.Context(), rp, req.SecurityPolicy, wantType); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	err := patcher.PatchGCPBackendService(r.Context(), scopedDriverName(rp, rp.ResourceName), func(tg *lbdriver.TargetGroupInfo) {
		delete(tg.Tags, tag)

		if req.SecurityPolicy != "" {
			tg.Tags[tag] = req.SecurityPolicy
		}

		bumpGeneration(tg.Tags, bsGenerationTag)
	})
	if err != nil {
		writeBackendServiceErr(w, rp, err)
		return
	}

	op := h.ops.RecordDone(hostOf(r), rp.Project, rp.Scope, rp.ScopeName, resourceBackendServices, rp.ResourceName, rp.Action)
	gcprest.WriteJSON(w, http.StatusOK, op)
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) requireSecurityPolicy(ctx context.Context, rp gcprest.ResourcePath, ref, wantType string) error {
	store, ok := h.gcpStore()
	if !ok || ref == "" {
		return nil
	}

	res, err := store.GetGCPResource(ctx, resourceSecurityPolicies, scopeKeyOf(rp), lastPathSegment(ref))
	if cerrors.IsNotFound(err) || (err == nil && !refInProject(ref, rp.Project)) {
		return invalidRefErr(fieldSecurityPolicy, ref, "security_policy")
	}

	if err != nil {
		return err
	}

	if typ, _ := res.Body["type"].(string); typ != wantType {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid value for field 'resource.securityPolicy': '%s'. The security policy must be of type %s.", ref, wantType)
	}

	return nil
}

// writeBackendServiceErr reports a missing backend service by its client-facing
// name, as GET does, since the provider names the scope-qualified store key.
//
//nolint:gocritic // rp is a request-scoped value
func writeBackendServiceErr(w http.ResponseWriter, rp gcprest.ResourcePath, err error) {
	if cerrors.IsNotFound(err) {
		err = cerrors.Newf(cerrors.NotFound, "backend service %q not found", rp.ResourceName)
	}

	gcprest.WriteCErr(w, err)
}
