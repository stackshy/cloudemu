package vpc

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/computeop"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	// orgPrefix is the URL space of hierarchical firewall policies, which belong
	// to no project.
	orgPrefix = gcprest.BasePrefix + "locations/global/"

	listAssociationsName  = "listAssociations"
	policyTargetsListKind = "compute#firewallPoliciesListAssociations"

	getAssociationAction  = "getAssociation"
	getMirrorRuleAction   = "getPacketMirroringRule"
	addAssociationAction  = "addAssociation"
	addRuleAction         = "addRule"
	addMirrorRuleAction   = "addPacketMirroringRule"
	patchRuleAction       = "patchRule"
	patchMirrorRuleAction = "patchPacketMirroringRule"
)

func isOrgPath(path string) bool {
	rest, ok := strings.CutPrefix(path, orgPrefix)
	if !ok {
		return false
	}

	first, _, _ := strings.Cut(rest, "/")

	return first == netdriver.GCPColFirewallPolicies
}

// routePolicyAction serves the rule and association verbs of a firewall
// policy.
func (h *Handler) routePolicyAction(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, action string) {
	read := r.Method == http.MethodGet

	switch {
	case read && action == getAssociationAction:
		h.getAssociation(w, r, key)
	case read && (action == "getRule" || action == getMirrorRuleAction):
		h.getPolicyRule(w, r, key, action == getMirrorRuleAction)
	case r.Method != http.MethodPost:
		methodNotAllowed(w)
	default:
		h.changePolicy(w, r, key, action)
	}
}

// ruleRef reads the ?priority= a rule verb names.
func ruleRef(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, mirroring bool,
) (netdriver.GCPPolicyRuleRef, bool) {
	raw := r.URL.Query().Get("priority")

	priority, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		writeInvalidField(w, "priority", raw, "")
		return netdriver.GCPPolicyRuleRef{}, false
	}

	return netdriver.GCPPolicyRuleRef{Policy: key, Priority: priority, Mirroring: mirroring}, true
}

func (h *Handler) getPolicyRule(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, mirroring bool) {
	ref, ok := ruleRef(w, r, key, mirroring)
	if !ok {
		return
	}

	body, err := h.netRes.GetGCPPolicyRule(r.Context(), ref)
	if err != nil {
		writeNetError(w, err)
		return
	}

	writeExpanded(w, r, body)
}

func (h *Handler) getAssociation(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey) {
	body, err := h.netRes.GetGCPPolicyAssociation(r.Context(), key, r.URL.Query().Get("name"))
	if err != nil {
		writeNetError(w, err)
		return
	}

	writeExpanded(w, r, body)
}

func writeExpanded(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		writeNetError(w, err)
		return
	}

	expandRefs(obj, "", hostOf(r)+gcprest.BasePrefix)
	gcprest.WriteJSON(w, http.StatusOK, obj)
}

// policyBody decodes the request body of the verbs that take one.
func policyBody(w http.ResponseWriter, r *http.Request, action string) (json.RawMessage, bool) {
	switch action {
	case addRuleAction, patchRuleAction, addMirrorRuleAction, patchMirrorRuleAction, addAssociationAction:
		var body json.RawMessage
		ok := gcprest.DecodeJSON(w, r, &body)

		return body, ok
	}

	return nil, true
}

// changePolicy runs one mutating policy verb and answers its operation.
func (h *Handler) changePolicy(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, action string) {
	body, ok := policyBody(w, r, action)
	if !ok {
		return
	}

	var err error

	switch action {
	case addRuleAction, addMirrorRuleAction:
		ref := netdriver.GCPPolicyRuleRef{Policy: key, Mirroring: action != addRuleAction}
		err = h.netRes.AddGCPPolicyRule(r.Context(), ref, body)
	case patchRuleAction, patchMirrorRuleAction, "removeRule", "removePacketMirroringRule":
		ref, ok := ruleRef(w, r, key, strings.Contains(action, "PacketMirroring"))
		if !ok {
			return
		}

		err = h.changeRule(r, &ref, body)
	default:
		var known bool

		if known, err = h.changeAttachment(r, key, action, body); !known {
			gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown action "+action))
			return
		}
	}

	if err != nil {
		writeNetError(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostOf(r))
}

// changeRule patches a rule when there is a body and removes it otherwise.
func (h *Handler) changeRule(r *http.Request, ref *netdriver.GCPPolicyRuleRef, body json.RawMessage) error {
	if body == nil {
		return h.netRes.RemoveGCPPolicyRule(r.Context(), *ref)
	}

	return h.netRes.PatchGCPPolicyRule(r.Context(), *ref, body)
}

// changeAttachment serves the verbs that change where a policy applies or what
// it holds as a whole. known is false for any other verb.
func (h *Handler) changeAttachment(r *http.Request, key netdriver.GCPNetKey, action string, body json.RawMessage,
) (known bool, err error) {
	q := r.URL.Query()

	switch action {
	case addAssociationAction:
		replace := q.Get("replaceExistingAssociation") == trueValue
		return true, h.netRes.AddGCPPolicyAssociation(r.Context(), key, body, replace)
	case "removeAssociation":
		return true, h.netRes.RemoveGCPPolicyAssociation(r.Context(), key, q.Get("name"))
	case "cloneRules":
		return true, h.netRes.CloneGCPPolicyRules(r.Context(), key, sourcePolicyKey(r, key))
	case "move":
		return true, h.netRes.MoveGCPFirewallPolicy(r.Context(), key, q.Get("parentId"))
	}

	return false, nil
}

// sourcePolicyKey reads ?sourceFirewallPolicy=, a URL or a name in the same
// scope as dst.
func sourcePolicyKey(r *http.Request, dst netdriver.GCPNetKey) netdriver.GCPNetKey {
	ref := r.URL.Query().Get("sourceFirewallPolicy")
	src := dst
	src.Name = lastSegment(ref)

	if p := refProject(ref, ""); p != "" {
		src.Project = p
	}

	return src
}

// policyParent is the node a hierarchical policy belongs to, "organizations/1".
func (h *Handler) policyParent(r *http.Request, key netdriver.GCPNetKey) string {
	rec, err := h.netRes.GetGCPNetResource(r.Context(), key)
	if err != nil {
		return ""
	}

	return bodyString(rec.Body, "parent")
}

// withOrgChange is gcprest.WithComputeChange for the project-less URLs. The
// operation's name carries the parent's number ("org-{number}-operation-..."):
// gcloud reads the parent it polls with out of it. The provider can't name the
// parent of a policy it just deleted.
func (h *Handler) withOrgChange(r *http.Request, key netdriver.GCPNetKey, action string) *http.Request {
	c := computeop.Change{
		Scope: computeop.ScopeOrganization, Collection: key.Collection, Name: key.Name, Type: gcprest.ComputeVerb(r.Method, action),
	}
	if key.Name != "" {
		c.NamePrefix = "org-" + lastSegment(h.policyParent(r, key)) + "-"
	}

	return r.WithContext(computeop.WithRequest(r.Context(), c))
}

// serveOrg routes /compute/v1/locations/global/firewallPolicies.
func (h *Handler) serveOrg(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, orgPrefix), "/")

	const maxParts = 3
	if len(parts) > maxParts {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unknown path"))
		return
	}

	parts = append(parts, "", "")
	name, action := parts[1], parts[2]
	key := netdriver.GCPNetKey{
		Collection: netdriver.GCPColFirewallPolicies, Scope: netdriver.GCPScopeOrganization, Name: name,
	}

	r = h.withOrgChange(r, key, action)

	switch {
	case name == "":
		h.routeOrgCollection(w, r, key)
	case name == listAssociationsName && action == "":
		h.listPolicyAssociations(w, r)
	case gcpiam.IsVerb(action):
		h.serveOrgIAM(w, r, key, action)
	case action != "":
		h.routePolicyAction(w, r, key, action)
	default:
		h.routeOrgPolicy(w, r, key)
	}
}

func (h *Handler) serveOrgIAM(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, action string) {
	rp := gcprest.ResourcePath{Scope: gcprest.ScopeGlobal, ResourceType: key.Collection, ResourceName: key.Name, Action: action}
	gcpiam.ServeCompute(w, r, rp, h.iam, func() error {
		_, err := h.netRes.GetGCPNetResource(r.Context(), key)
		return err
	})
}

func (h *Handler) routeOrgCollection(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey) {
	parent := r.URL.Query().Get("parentId")

	switch r.Method {
	case http.MethodGet:
		h.listNet(w, r, key, parent)
	case http.MethodPost:
		var obj map[string]any
		if !gcprest.DecodeJSON(w, r, &obj) {
			return
		}

		if obj == nil {
			obj = map[string]any{}
		}

		if parent != "" {
			obj["parent"] = parent
		}

		body, err := json.Marshal(obj)
		if err != nil {
			writeNetError(w, err)
			return
		}

		if _, err := h.netRes.CreateGCPNetResource(r.Context(), key, body); err != nil {
			writeNetError(w, err)
			return
		}

		gcprest.WriteComputeOperation(w, r, hostOf(r))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) routeOrgPolicy(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey) {
	switch r.Method {
	case http.MethodGet:
		h.routeNetResource(w, r, key)
	case http.MethodPatch:
		var body json.RawMessage
		if !gcprest.DecodeJSON(w, r, &body) {
			return
		}

		if _, err := h.netRes.PatchGCPNetResource(r.Context(), key, body); err != nil {
			writeNetError(w, err)
			return
		}

		gcprest.WriteComputeOperation(w, r, hostOf(r))
	case http.MethodDelete:
		if err := h.netRes.DeleteGCPNetResource(r.Context(), key); err != nil {
			writeNetError(w, err)
			return
		}

		gcprest.WriteComputeOperation(w, r, hostOf(r))
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) listPolicyAssociations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}

	assocs, err := h.netRes.ListGCPPolicyAssociations(r.Context(), r.URL.Query().Get("targetResource"))
	if err != nil {
		writeNetError(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{fieldKindName: policyTargetsListKind, "associations": assocs})
}

// regionEffectiveFirewalls serves regionNetworkFirewallPolicies
// getEffectiveFirewalls for ?network=.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) regionEffectiveFirewalls(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}

	network := r.URL.Query().Get("network")
	if network == "" {
		gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonRequired, "Required parameter 'network' not specified"))
		return
	}

	rp.ResourceName = lastSegment(network)
	h.writeEffectiveFirewalls(w, r, rp, rp.ScopeName)
}
