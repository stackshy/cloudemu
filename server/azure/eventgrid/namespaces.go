package eventgrid

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	typeNamespaces            = "namespaces"
	namespaceResourceType     = "Microsoft.EventGrid/namespaces"
	namespaceTopicType        = "Microsoft.EventGrid/namespaces/topics"
	namespaceSubscriptionType = "Microsoft.EventGrid/namespaces/topics/eventSubscriptions"
	segTopics                 = "topics"
	actionRegenerateKey       = "regenerateKey"
)

// nsPath is a parsed namespace URL: the namespace (empty for a list) and the
// segments after it.
type nsPath struct {
	sub, rg, name string
	rest          []string
}

func parseNamespacePath(rp *azurearm.ResourcePath, path string) nsPath {
	np := nsPath{sub: rp.Subscription, rg: rp.ResourceGroup, name: rp.ResourceName}

	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if strings.EqualFold(parts[i], typeNamespaces) && parts[i+1] == rp.ResourceName {
			np.rest = parts[i+2:]
			break
		}
	}

	return np
}

func (np *nsPath) ref() ebdriver.EventGridRef {
	return ebdriver.EventGridRef{Subscription: np.sub, ResourceGroup: np.rg, Name: np.name}
}

func (np *nsPath) id() string {
	return azurearm.BuildResourceID(np.sub, np.rg, providerName, typeNamespaces, np.name)
}

// serveNamespaces routes Microsoft.EventGrid/namespaces and its children.
func (h *Handler) serveNamespaces(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if h.namespaces == nil {
		azurearm.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "Event Grid namespaces are not supported by this backend"))
		return
	}

	np := parseNamespacePath(rp, r.URL.Path)

	switch {
	case np.name == "":
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listNamespaces(w, r, &np)
	case len(np.rest) == 0:
		h.serveNamespace(w, r, &np)
	case len(np.rest) == 1 && r.Method == http.MethodPost:
		h.serveNamespaceKeys(w, r, &np, np.rest[0])
	case strings.EqualFold(np.rest[0], segTopics):
		h.serveNamespaceTopicPath(w, r, &np)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath,
			"unsupported Event Grid namespace sub-resource"))
	}
}

func (h *Handler) serveNamespace(w http.ResponseWriter, r *http.Request, np *nsPath) {
	switch r.Method {
	case http.MethodPut:
		h.putNamespace(w, r, np)
	case http.MethodPatch:
		h.patchNamespace(w, r, np)
	case http.MethodGet:
		ns, err := h.namespaces.GetNamespace(r.Context(), np.ref())
		if err != nil {
			writeNamespaceError(w, np, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, namespaceToJSON(ns))
	case http.MethodDelete:
		existed, err := h.namespaces.DeleteNamespace(r.Context(), np.ref())
		writeDeleted(w, existed, err)
	default:
		writeMethodNotAllowed(w)
	}
}

// namespaceJSON is the ARM Namespace resource shape.
type namespaceJSON struct {
	ID         string             `json:"id,omitempty"`
	Name       string             `json:"name,omitempty"`
	Type       string             `json:"type,omitempty"`
	Location   string             `json:"location,omitempty"`
	Tags       map[string]*string `json:"tags,omitempty"`
	Sku        json.RawMessage    `json:"sku,omitempty"`
	Identity   json.RawMessage    `json:"identity,omitempty"`
	Properties json.RawMessage    `json:"properties,omitempty"`
}

func (h *Handler) putNamespace(w http.ResponseWriter, r *http.Request, np *nsPath) {
	var body namespaceJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if body.Location == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonLocationRequired,
			"The location property is required for this definition."))
		return
	}

	ns, created, err := h.namespaces.PutNamespace(r.Context(), np.ref(), ebdriver.EventGridNamespaceInput{
		Location: body.Location, Tags: tagsFromPtr(body.Tags), Sku: body.Sku, Identity: body.Identity, Properties: body.Properties,
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, namespaceToJSON(ns))
}

// patchNamespace applies Namespaces.Update: tags are replaced when sent, sku and
// identity replaced, and properties merged key by key.
func (h *Handler) patchNamespace(w http.ResponseWriter, r *http.Request, np *nsPath) {
	cur, err := h.namespaces.GetNamespace(r.Context(), np.ref())
	if err != nil {
		writeNamespaceError(w, np, err)
		return
	}

	var body struct {
		Tags       map[string]*string `json:"tags"`
		Sku        json.RawMessage    `json:"sku"`
		Identity   json.RawMessage    `json:"identity"`
		Properties json.RawMessage    `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if body.Tags != nil {
		cur.Tags = tagsFromPtr(body.Tags)
	}

	if len(body.Sku) > 0 {
		cur.Sku = body.Sku
	}

	if len(body.Identity) > 0 {
		cur.Identity = body.Identity
	}

	cur.Properties = ebdriver.MergeEventGridProperties(cur.Properties, body.Properties)

	ns, _, err := h.namespaces.PutNamespace(r.Context(), np.ref(), cur.EventGridNamespaceInput)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, namespaceToJSON(ns))
}

func (h *Handler) listNamespaces(w http.ResponseWriter, r *http.Request, np *nsPath) {
	list, err := h.namespaces.ListNamespaces(r.Context(), np.sub, np.rg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]namespaceJSON, 0, len(list))
	for i := range list {
		out = append(out, namespaceToJSON(&list[i]))
	}

	writeList(w, out)
}

// serveNamespaceKeys serves Namespaces.ListSharedAccessKeys and RegenerateKey.
func (h *Handler) serveNamespaceKeys(w http.ResponseWriter, r *http.Request, np *nsPath, action string) {
	var (
		keys *ebdriver.EventGridKeys
		err  error
	)

	switch action {
	case actionListKeys:
		keys, err = h.namespaces.NamespaceKeys(r.Context(), np.ref())
	case actionRegenerateKey:
		var body regenerateKeyRequest
		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		keys, err = h.namespaces.RegenerateNamespaceKey(r.Context(), np.ref(), body.KeyName)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "unsupported Event Grid namespace action"))
		return
	}

	if err != nil {
		writeNamespaceError(w, np, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, topicSharedAccessKeys{Key1: keys.Key1, Key2: keys.Key2})
}

func namespaceToJSON(ns *ebdriver.EventGridNamespace) namespaceJSON {
	props := map[string]any{}
	if len(ns.Properties) > 0 {
		_ = json.Unmarshal(ns.Properties, &props)
	}

	props["provisioningState"] = provisioningSucceeded
	setDefault(props, "publicNetworkAccess", defaultPublicNetworkAccess)
	setDefault(props, "minimumTlsVersionAllowed", "1.2")
	setDefault(props, "isZoneRedundant", false)

	topicsCfg, _ := props["topicsConfiguration"].(map[string]any)
	if topicsCfg == nil {
		topicsCfg = map[string]any{}
	}

	topicsCfg["hostname"] = ns.Name + "." + strings.ToLower(strings.ReplaceAll(ns.Location, " ", "")) + "-1.eventgrid.azure.net"
	props["topicsConfiguration"] = topicsCfg

	sku := ns.Sku
	if len(sku) == 0 {
		sku = json.RawMessage(`{"name":"Standard","capacity":1}`)
	}

	raw, _ := json.Marshal(props)

	return namespaceJSON{
		ID:         azurearm.BuildResourceID(ns.Subscription, ns.ResourceGroup, providerName, typeNamespaces, ns.Name),
		Name:       ns.Name,
		Type:       namespaceResourceType,
		Location:   ns.Location,
		Tags:       tagsToPtr(ns.Tags),
		Sku:        sku,
		Identity:   ns.Identity,
		Properties: raw,
	}
}

func setDefault(m map[string]any, key string, value any) {
	if _, ok := m[key]; !ok {
		m[key] = value
	}
}

// writeNamespaceError answers a failed call on a namespace: ARM's message for
// an absent namespace, any other error as it is.
func writeNamespaceError(w http.ResponseWriter, np *nsPath, err error) {
	if cerrors.IsNotFound(err) {
		writeNamespaceNotFound(w, np)
		return
	}

	azurearm.WriteCErr(w, err)
}

func writeNamespaceNotFound(w http.ResponseWriter, np *nsPath) {
	azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, azurearm.ResourceNotFoundMessage(namespaceResourceType+"/"+np.name, np.rg)))
}

// writeChildWriteError answers a failed child write: ARM's
// ParentResourceNotFound for an absent parent, any other error as it is.
func writeChildWriteError(w http.ResponseWriter, err error, childType, parentID string) {
	if cerrors.IsNotFound(err) {
		writeParentNotFound(w, childType, parentID)
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeParentNotFound answers a child write whose parent does not exist, with
// ARM's ParentResourceNotFound.
func writeParentNotFound(w http.ResponseWriter, childType, parentID string) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonParentResourceNotFound,
		"Failed to perform 'write' on resource(s) of type '"+childType+
			"', because the parent resource '"+parentID+"' could not be found."))
}

// writeDeleted answers a delete that failed with err or found something or not.
func writeDeleted(w http.ResponseWriter, existed bool, err error) {
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

// writeDeleteStatus answers an ARM delete: 200 when something was deleted, 204
// when it was already gone.
func writeDeleteStatus(w http.ResponseWriter, deleted bool) {
	if deleted {
		w.WriteHeader(http.StatusOK)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// writeList answers 200 with an ARM list body, {"value": items}.
func writeList[T any](w http.ResponseWriter, items []T) {
	azurearm.WriteJSON(w, http.StatusOK, struct {
		Value []T `json:"value"`
	}{Value: items})
}
