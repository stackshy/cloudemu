package vcn

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// serveNSG routes the NSG collection and its rule and VNIC sub-collections.
func (h *Handler) serveNSG(w http.ResponseWriter, r *http.Request, rt route) {
	switch rt.Sub {
	case subSecurityRules:
		h.listSecurityRules(w, r, rt.ID)
	case subVNICs:
		h.listNSGVNICs(w, r, rt.ID)
	case subActions:
		h.nsgAction(w, r, rt)
	default:
		serveCRUD(w, r, rt, h.nsgOps())
	}
}

func (h *Handler) nsgOps() crud {
	return crud{
		create: h.createNSG,
		list:   h.listNSGs,
		get:    h.getNSG,
		update: h.updateNSG,
		remove: h.deleteNSG,
	}
}

func (h *Handler) createNSG(w http.ResponseWriter, r *http.Request) {
	var req nsgRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	ctx := scope.WithNamedCompartment(r.Context(), req.CompartmentID)
	info, err := h.net.CreateSecurityGroup(ctx, netdriver.SecurityGroupConfig{
		Name:  req.DisplayName,
		VPCID: req.VCNID,
		Tags:  withInternal(req.FreeformTags, tagDisplayName, req.DisplayName),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toNSGResponse(info))
}

func (h *Handler) listNSGs(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	infos, err := h.net.DescribeSecurityGroups(r.Context(), nil)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	scopedList(h, w, r, compartmentID, infos,
		func(v *netdriver.SecurityGroupInfo) (string, string) { return v.ID, v.VPCID },
		h.toNSGResponse)
}

func (h *Handler) getNSG(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetNSG(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, h.toNSGResponse(info))
}

func (h *Handler) updateNSG(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.extras.GetNSG(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	var req nsgRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	tags := updatedTags(info.Tags, req.FreeformTags, tagDisplayName, req.DisplayName)

	if err := h.extras.SetTags(id, tags); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	info.Tags = tags

	ocirest.WriteJSON(w, r, http.StatusOK, h.toNSGResponse(info))
}

func (h *Handler) deleteNSG(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.net.DeleteSecurityGroup(r.Context(), id); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

// listSecurityRules answers the NSG's securityRules sub-collection.
func (h *Handler) listSecurityRules(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, r)
		return
	}

	info, err := h.extras.GetNSG(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	rules := wireRules(info)

	if want := r.URL.Query().Get("direction"); want != "" {
		filtered := make([]securityRule, 0, len(rules))

		for i := range rules {
			if rules[i].Direction == want {
				filtered = append(filtered, rules[i])
			}
		}

		rules = filtered
	}

	page, ok := paginate(w, r, rules)
	if !ok {
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, page)
}

// listNSGVNICs answers the NSG's vnics sub-collection.
func (h *Handler) listNSGVNICs(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, r)
		return
	}

	vnics, err := h.extras.VNICsInNSG(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	out := make([]nsgVNICResponse, 0, len(vnics))
	for i := range vnics {
		out = append(out, nsgVNICResponse{VNICID: vnics[i].ID})
	}

	page, ok := paginate(w, r, out)
	if !ok {
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, page)
}

// nsgAction serves the rule mutations, which OCI models as actions rather
// than as writes to the sub-collection.
func (h *Handler) nsgAction(w http.ResponseWriter, r *http.Request, rt route) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	switch rt.Action {
	case actionAddRules:
		h.addSecurityRules(w, r, rt.ID)
	case actionRemoveRules:
		h.removeSecurityRules(w, r, rt.ID)
	case actionUpdateRules:
		h.updateSecurityRules(w, r, rt.ID)
	case actionChangeCompartment:
		h.changeCompartment(w, r, rt.ID)
	default:
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.NotFound, "unknown action "+rt.Action))
	}
}

func (h *Handler) addSecurityRules(w http.ResponseWriter, r *http.Request, id string) {
	var req securityRulesRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	added, err := h.extras.AddNSGRules(r.Context(), id, toDriverRules(req.SecurityRules))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toRulesResponse(added))
}

func (h *Handler) removeSecurityRules(w http.ResponseWriter, r *http.Request, id string) {
	var req removeSecurityRulesRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.extras.RemoveNSGRules(r.Context(), id, req.SecurityRuleIDs); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

// updateSecurityRules replaces rules by id, which OCI does in place.
func (h *Handler) updateSecurityRules(w http.ResponseWriter, r *http.Request, id string) {
	var req securityRulesRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	updated, err := h.extras.UpdateNSGRules(r.Context(), id, toDriverRules(req.SecurityRules))
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, toRulesResponse(updated))
}

func toDriverRules(rules []securityRule) []netdriver.OCINSGRule {
	out := make([]netdriver.OCINSGRule, 0, len(rules))

	for i := range rules {
		egress := rules[i].Direction == directionEgress
		out = append(out, netdriver.OCINSGRule{ID: rules[i].ID, Egress: egress, Rule: toDriverRule(&rules[i], egress)})
	}

	return out
}

func toRulesResponse(rules []netdriver.OCINSGRule) securityRulesResponse {
	out := make([]securityRule, 0, len(rules))
	for i := range rules {
		out = append(out, toWireRule(&rules[i].Rule, rules[i].Egress))
	}

	return securityRulesResponse{SecurityRules: out}
}

// wireRules renders an NSG's rules in OCI's shape, ingress first.
func wireRules(info *netdriver.SecurityGroupInfo) []securityRule {
	out := make([]securityRule, 0, len(info.IngressRules)+len(info.EgressRules))

	for i := range info.IngressRules {
		out = append(out, toWireRule(&info.IngressRules[i], false))
	}

	for i := range info.EgressRules {
		out = append(out, toWireRule(&info.EgressRules[i], true))
	}

	return out
}

func (h *Handler) toNSGResponse(info *netdriver.SecurityGroupInfo) nsgResponse {
	return nsgResponse{
		ID:             info.ID,
		CompartmentID:  h.compartmentOf(info.ID),
		VCNID:          info.VPCID,
		DisplayName:    tagOr(info.Tags, tagDisplayName, info.Name),
		LifecycleState: lifecycleAvailable,
		TimeCreated:    h.extras.Created(info.ID),
		FreeformTags:   freeformOf(info.Tags),
		DefinedTags:    definedTags{},
	}
}
