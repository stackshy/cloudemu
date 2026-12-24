package vpc

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	// orgPrefix is the URL space of hierarchical firewall policies and their
	// operations, which belong to no project.
	orgPrefix = gcprest.BasePrefix + "locations/global/"

	orgOperations         = "operations"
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

	return first == netdriver.GCPColFirewallPolicies || first == orgOperations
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
		writeNetError(w, err, false)
		return
	}

	writeExpanded(w, r, body)
}

func (h *Handler) getAssociation(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey) {
	body, err := h.netRes.GetGCPPolicyAssociation(r.Context(), key, r.URL.Query().Get("name"))
	if err != nil {
		writeNetError(w, err, false)
		return
	}

	writeExpanded(w, r, body)
}

func writeExpanded(w http.ResponseWriter, r *http.Request, body json.RawMessage) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		writeNetError(w, err, false)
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
			gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown action "+action)
			return
		}
	}

	if err != nil {
		writeNetError(w, err, false)
		return
	}

	h.writePolicyOp(w, r, key, "", action)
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

func (h *Handler) writePolicyOp(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, id, opType string) {
	if key.Scope != netdriver.GCPScopeOrganization {
		h.writeNetOp(w, r, key, id, opType)
		return
	}

	h.writeOrgOp(w, r, key, h.policyParent(r, key), opType)
}

func (h *Handler) policyParent(r *http.Request, key netdriver.GCPNetKey) string {
	rec, err := h.netRes.GetGCPNetResource(r.Context(), key)
	if err != nil {
		return ""
	}

	return bodyString(rec.Body, "parent")
}

// writeOrgOp answers the done operation of a change to a hierarchical policy.
// The name carries the parent's number ("org-{number}-operation-..."): gcloud
// reads the parent it polls with out of it.
func (h *Handler) writeOrgOp(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, parent, opType string) {
	op := gcprest.NewDoneOperation(hostOf(r), "", netdriver.GCPScopeOrganization, "", key.Collection,
		key.Name, opType)
	op.TargetID = key.Name
	op.Name = "org-" + lastSegment(parent) + "-" + op.Name

	h.ops.Record("", netdriver.GCPScopeOrganization, "", &op)
	gcprest.WriteJSON(w, http.StatusOK, orgOperation(r, &op))
}

// orgOperation points an operation's links at the project-less URL space.
func orgOperation(r *http.Request, op *gcprest.Operation) gcprest.Operation {
	out := *op
	base := hostOf(r) + orgPrefix
	out.SelfLink = base + orgOperations + "/" + out.Name
	out.TargetLink = base + netdriver.GCPColFirewallPolicies + "/" + out.TargetID

	return out
}

// serveOrg routes /compute/v1/locations/global/{firewallPolicies,operations}.
func (h *Handler) serveOrg(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, orgPrefix), "/")

	const maxParts = 3
	if len(parts) > maxParts {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown path")
		return
	}

	parts = append(parts, "", "")
	collection, name, action := parts[0], parts[1], parts[2]
	key := netdriver.GCPNetKey{
		Collection: netdriver.GCPColFirewallPolicies, Scope: netdriver.GCPScopeOrganization, Name: name,
	}

	switch {
	case collection == orgOperations:
		h.serveOrgOperation(w, r, name, action)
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
			writeNetError(w, err, false)
			return
		}

		rec, err := h.netRes.CreateGCPNetResource(r.Context(), key, body)
		if err != nil {
			writeNetError(w, err, false)
			return
		}

		h.writePolicyOp(w, r, rec.GCPNetKey, rec.ID, "insert")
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
			writeNetError(w, err, false)
			return
		}

		h.writePolicyOp(w, r, key, "", "patch")
	case http.MethodDelete:
		parent := h.policyParent(r, key)

		if err := h.netRes.DeleteGCPNetResource(r.Context(), key); err != nil {
			writeNetError(w, err, true)
			return
		}

		h.writeOrgOp(w, r, key, parent, "delete")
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
		writeNetError(w, err, false)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{fieldKindName: policyTargetsListKind, "associations": assocs})
}

// serveOrgOperation answers the polls of organization operations.
func (h *Handler) serveOrgOperation(w http.ResponseWriter, r *http.Request, name, action string) {
	op, ok := h.ops.Get("", netdriver.GCPScopeOrganization, "", name)
	if !ok || (action != "" && action != "wait") {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "The resource 'operations/"+name+"' was not found")
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, orgOperation(r, &op))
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
		gcprest.WriteError(w, http.StatusBadRequest, "required", "Required parameter 'network' not specified")
		return
	}

	rp.ResourceName = lastSegment(network)
	h.writeEffectiveFirewalls(w, r, rp, rp.ScopeName)
}
