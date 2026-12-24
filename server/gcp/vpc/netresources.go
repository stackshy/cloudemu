package vpc

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	setIPLabelsAction  = "setLabels"
	getStatusAction    = "getStatus"
	announceAction     = "announce"
	withdrawAction     = "withdraw"
	getEffectiveName   = "getEffectiveFirewalls"
	fieldStatusName    = "status"
	fieldSelfLink      = "selfLink"
	statusAnnounced    = "ANNOUNCED_TO_INTERNET"
	statusNotAnnounced = "PTR_CONFIGURED"

	fieldKindName     = "kind"
	fieldVPNGateway   = "vpnGateway"
	fieldInterconnect = "interconnect"
	fieldAttachment   = "interconnectAttachment"
)

// isNetCollection reports whether a compute resource type is one of the
// GCP-only collections.
func isNetCollection(resourceType string) bool {
	_, ok := netCollectionKinds(resourceType)
	return ok
}

// netCollectionKinds names the compute kind of a collection's resources.
func netCollectionKinds(collection string) (kind string, ok bool) {
	kinds := [][2]string{
		{netdriver.GCPColFirewallPolicies, "firewallPolicy"},
		{netdriver.GCPColVPNGateways, fieldVPNGateway},
		{netdriver.GCPColVPNTunnels, "vpnTunnel"},
		{netdriver.GCPColExternalGateways, "externalVpnGateway"},
		{netdriver.GCPColInterconnects, fieldInterconnect},
		{netdriver.GCPColAttachments, fieldAttachment},
		{netdriver.GCPColPacketMirrorings, "packetMirroring"},
		{netdriver.GCPColDelegated, "publicDelegatedPrefix"},
		{netdriver.GCPColAdvertised, "publicAdvertisedPrefix"},
	}

	for _, k := range kinds {
		if k[0] == collection {
			return k[1], true
		}
	}

	return "", false
}

// writeNetError maps a provider error. A failed precondition on a delete is a
// resource still in use; on anything else it is a stale fingerprint.
func writeNetError(w http.ResponseWriter, err error, deleting bool) {
	switch {
	case cerrors.IsFailedPrecondition(err) && deleting:
		gcprest.WriteError(w, http.StatusBadRequest, "resourceInUseByAnotherResource", cerrors.Message(err))
	case cerrors.IsFailedPrecondition(err):
		gcprest.WriteError(w, http.StatusPreconditionFailed, "conditionNotMet", cerrors.Message(err))
	case cerrors.GetCode(err) == cerrors.ResourceExhausted:
		gcprest.WriteError(w, http.StatusBadRequest, "quotaExceeded", cerrors.Message(err))
	case cerrors.GetCode(err) == cerrors.Unimplemented:
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", cerrors.Message(err))
	default:
		gcprest.WriteCErr(w, err)
	}
}

//nolint:gocritic // rp is a request-scoped value
func netKey(rp gcprest.ResourcePath) netdriver.GCPNetKey {
	return netdriver.GCPNetKey{
		Collection: rp.ResourceType, Project: rp.Project, Scope: scopeOf(rp), Name: rp.ResourceName,
	}
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeNetResources(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if h.netRes == nil || !isNetCollection(rp.ResourceType) {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown resource type")
		return
	}

	switch {
	case rp.Scope == gcprest.ScopeAggregated:
		h.aggregatedListNet(w, r, rp)
	case rp.ResourceName == "":
		h.routeNetCollection(w, r, rp)
	case rp.Action != "":
		h.routeNetAction(w, r, rp)
	case rp.ResourceName == getEffectiveName && rp.ResourceType == netdriver.GCPColFirewallPolicies &&
		rp.Scope == gcprest.ScopeRegions:
		h.regionEffectiveFirewalls(w, r, rp)
	default:
		h.routeNetResource(w, r, netKey(rp))
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeNetCollection(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	switch r.Method {
	case http.MethodPost:
		var body json.RawMessage
		if !gcprest.DecodeJSON(w, r, &body) {
			return
		}

		key := netKey(rp)
		key.Name = rawName(body)

		rec, err := h.netRes.CreateGCPNetResource(r.Context(), key, body)
		if err != nil {
			writeNetError(w, err, false)
			return
		}

		h.writeNetOp(w, r, rec.GCPNetKey, rec.ID, "insert")
	case http.MethodGet:
		h.listNet(w, r, netKey(rp), "")
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) routeNetResource(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey) {
	switch {
	case r.Method == http.MethodGet:
		rec, err := h.netRes.GetGCPNetResource(r.Context(), key)
		if err != nil {
			writeNetError(w, err, false)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, netBody(r, rec))
	case r.Method == http.MethodPatch && patchableCollection(key.Collection):
		var body json.RawMessage
		if !gcprest.DecodeJSON(w, r, &body) {
			return
		}

		rec, err := h.netRes.PatchGCPNetResource(r.Context(), key, body)
		if err != nil {
			writeNetError(w, err, false)
			return
		}

		h.writeNetOp(w, r, key, rec.ID, "patch")
	case r.Method == http.MethodDelete:
		if err := h.netRes.DeleteGCPNetResource(r.Context(), key); err != nil {
			writeNetError(w, err, true)
			return
		}

		h.writeNetOp(w, r, key, "", "delete")
	default:
		methodNotAllowed(w)
	}
}

// patchableCollection reports whether compute has a patch method for the
// collection.
func patchableCollection(collection string) bool {
	switch collection {
	case netdriver.GCPColVPNGateways, netdriver.GCPColVPNTunnels, netdriver.GCPColExternalGateways:
		return false
	}

	return true
}

// writeNetOp records and answers the done operation of a change to key.
func (h *Handler) writeNetOp(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, id, opType string) {
	scope, scopeName := gcprest.ScopeGlobal, ""
	if key.Scope != gcprest.ScopeGlobal {
		scope, scopeName = gcprest.ScopeRegions, key.Scope
	}

	gcprest.WriteJSON(w, http.StatusOK,
		h.ops.RecordDoneTarget(hostOf(r), key.Project, scope, scopeName, key.Collection, key.Name, id, opType))
}

// netBody is a resource as served: references and the self link are absolute.
func netBody(r *http.Request, rec *netdriver.GCPNetResource) json.RawMessage {
	var obj map[string]any
	if err := json.Unmarshal(rec.Body, &obj); err != nil {
		return rec.Body
	}

	prefix := hostOf(r) + gcprest.BasePrefix
	expandRefs(obj, "", prefix)

	obj[fieldSelfLink] = prefix + netResourcePath(rec.GCPNetKey)

	if rec.Collection == netdriver.GCPColFirewallPolicies {
		obj["selfLinkWithId"] = prefix + netResourcePath(netdriver.GCPNetKey{
			Collection: rec.Collection, Project: rec.Project, Scope: rec.Scope, Name: rec.ID,
		})
	}

	body, err := json.Marshal(obj)
	if err != nil {
		return rec.Body
	}

	return body
}

func netResourcePath(k netdriver.GCPNetKey) string {
	switch k.Scope {
	case netdriver.GCPScopeOrganization:
		return "locations/global/" + k.Collection + "/" + k.Name
	case netdriver.GCPScopeGlobal:
		return "projects/" + k.Project + "/global/" + k.Collection + "/" + k.Name
	}

	return "projects/" + k.Project + "/regions/" + k.Scope + "/" + k.Collection + "/" + k.Name
}

// isRefField reports whether a body field holds a resource reference.
func isRefField(field string) bool {
	switch field {
	case "network", fieldVPNGateway, "router", "peerGcpGateway", "peerExternalGateway", fieldInterconnect,
		fieldAttachment, "interconnectAttachments", "interconnects", "attachmentTarget", "url",
		"canonicalUrl", "parentPrefix", "region", "targetResources", "tunnelUrl":
		return true
	}

	return false
}

// expandRefs turns the relative paths of reference fields into self links.
func expandRefs(v any, field, prefix string) any {
	switch t := v.(type) {
	case string:
		if isRefField(field) && strings.HasPrefix(t, "projects/") {
			return prefix + t
		}
	case map[string]any:
		for k, c := range t {
			t[k] = expandRefs(c, k, prefix)
		}
	case []any:
		for i, c := range t {
			t[i] = expandRefs(c, field, prefix)
		}
	}

	return v
}

type netListResponse struct {
	Kind          string            `json:"kind"`
	ID            string            `json:"id"`
	Items         []json.RawMessage `json:"items"`
	SelfLink      string            `json:"selfLink,omitempty"`
	NextPageToken string            `json:"nextPageToken,omitempty"`
}

// listNet lists one scope. For organization policies parent filters them.
func (h *Handler) listNet(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, parent string) {
	recs, err := h.netRes.ListGCPNetResources(r.Context(), key.Collection, key.Project, key.Scope)
	if err != nil {
		writeNetError(w, err, false)
		return
	}

	bodies := make([]json.RawMessage, 0, len(recs))

	for i := range recs {
		if parent == "" || bodyString(recs[i].Body, "parent") == parent {
			bodies = append(bodies, netBody(r, &recs[i]))
		}
	}

	page, next, ok := gcplist.FilterPage(w, r, bodies, rawName)
	if !ok {
		return
	}

	kind, _ := netCollectionKinds(key.Collection)
	id := strings.TrimSuffix(netResourcePath(key), "/")

	gcprest.WriteJSON(w, http.StatusOK, netListResponse{
		Kind: "compute#" + kind + "List", ID: id, Items: page,
		SelfLink: hostOf(r) + gcprest.BasePrefix + id, NextPageToken: next,
	})
}

func bodyString(body json.RawMessage, field string) string {
	var obj map[string]any

	_ = json.Unmarshal(body, &obj)
	s, _ := obj[field].(string)

	return s
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) aggregatedListNet(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}

	recs, err := h.netRes.ListGCPNetResources(r.Context(), rp.ResourceType, rp.Project, "")
	if err != nil {
		writeNetError(w, err, false)
		return
	}

	all := make([]gcplist.Scoped[json.RawMessage], 0, len(recs))

	for i := range recs {
		scope := gcprest.ScopeGlobal
		if recs[i].Scope != gcprest.ScopeGlobal {
			scope = "regions/" + recs[i].Scope
		}

		all = append(all, gcplist.Scoped[json.RawMessage]{Scope: scope, Item: netBody(r, &recs[i])})
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, rawName)
	if !ok {
		return
	}

	items := make(map[string]map[string][]json.RawMessage, len(grouped))
	for scope, list := range grouped {
		items[scope] = map[string][]json.RawMessage{rp.ResourceType: list}
	}

	kind, _ := netCollectionKinds(rp.ResourceType)
	id := "projects/" + rp.Project + "/aggregated/" + rp.ResourceType

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{
		fieldKindName: "compute#" + kind + "AggregatedList", "id": id, "items": items,
		"selfLink": hostOf(r) + gcprest.BasePrefix + id, "nextPageToken": next,
	})
}

//nolint:gocritic // rp is a request-scoped value
func (h *Handler) routeNetAction(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	key := netKey(rp)

	switch {
	case gcpiam.IsVerb(rp.Action):
		gcpiam.ServeCompute(w, r, rp, h.iam, func() error {
			_, err := h.netRes.GetGCPNetResource(r.Context(), key)
			return err
		})
	case rp.Action == setIPLabelsAction && r.Method == http.MethodPost:
		h.setNetLabels(w, r, key)
	case key.Collection == netdriver.GCPColFirewallPolicies:
		h.routePolicyAction(w, r, key, rp.Action)
	default:
		h.routeOtherAction(w, r, key, rp.Action)
	}
}

// routeOtherAction serves a gateway's getStatus and a prefix's announce and
// withdraw.
func (h *Handler) routeOtherAction(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, action string) {
	announce := action == announceAction || action == withdrawAction

	switch {
	case key.Collection == netdriver.GCPColVPNGateways && action == getStatusAction && r.Method == http.MethodGet:
		h.vpnGatewayStatus(w, r, key)
	case announce && isPrefixCollection(key.Collection) && r.Method == http.MethodPost:
		h.announcePrefix(w, r, key, action)
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unknown action "+action)
	}
}

func isPrefixCollection(collection string) bool {
	return collection == netdriver.GCPColAdvertised || collection == netdriver.GCPColDelegated
}

func (h *Handler) setNetLabels(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey) {
	var req addressSetLabelsRequest
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.netRes.SetGCPNetResourceLabels(r.Context(), key, req.Labels, req.LabelFingerprint); err != nil {
		writeNetError(w, err, false)
		return
	}

	h.writeNetOp(w, r, key, "", setIPLabelsAction)
}

func (h *Handler) vpnGatewayStatus(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey) {
	body, err := h.netRes.GCPVPNGatewayStatus(r.Context(), key)
	if err != nil {
		writeNetError(w, err, false)
		return
	}

	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		writeNetError(w, err, false)
		return
	}

	expandRefs(obj, "", hostOf(r)+gcprest.BasePrefix)
	gcprest.WriteJSON(w, http.StatusOK, obj)
}

// announcePrefix answers announce and withdraw. Only an advertised prefix
// records a status; a delegated one just has to exist.
func (h *Handler) announcePrefix(w http.ResponseWriter, r *http.Request, key netdriver.GCPNetKey, action string) {
	var err error

	if key.Collection == netdriver.GCPColAdvertised {
		status := statusAnnounced
		if action == withdrawAction {
			status = statusNotAnnounced
		}

		_, err = h.netRes.PatchGCPNetResource(r.Context(), key, json.RawMessage(`{"status":"`+status+`"}`))
	} else {
		_, err = h.netRes.GetGCPNetResource(r.Context(), key)
	}

	if err != nil {
		writeNetError(w, err, false)
		return
	}

	h.writeNetOp(w, r, key, "", action)
}
