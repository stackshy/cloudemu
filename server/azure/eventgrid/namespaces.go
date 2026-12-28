package eventgrid

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	egprov "github.com/stackshy/cloudemu/v2/providers/azure/eventgrid"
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

// namespaceBackend is the Event Grid namespace (v2) capability of the event bus
// backend. The Azure eventgrid.Mock implements it; with another backend the
// namespace API answers 501.
type namespaceBackend interface {
	PutNamespace(ns *egprov.Namespace) (*egprov.Namespace, bool)
	GetNamespace(sub, rg, name string) (*egprov.Namespace, error)
	DeleteNamespace(ctx context.Context, sub, rg, name string) bool
	ListNamespaces(sub, rg string) []*egprov.Namespace
	NamespaceKeys(sub, rg, name string) (string, string, error)
	RegenerateNamespaceKey(sub, rg, name, keyName string) (string, string, error)
	PutNamespaceTopic(sub, rg, ns, topic string, props json.RawMessage) (*egprov.NamespaceTopic, bool, error)
	GetNamespaceTopic(sub, rg, ns, topic string) (*egprov.NamespaceTopic, error)
	DeleteNamespaceTopic(ctx context.Context, sub, rg, ns, topic string) bool
	ListNamespaceTopics(sub, rg, ns string) ([]*egprov.NamespaceTopic, error)
	PutNamespaceSubscription(sub, rg, ns, topic, name string, props json.RawMessage) (*egprov.NamespaceSubscription, bool, error)
	GetNamespaceSubscription(sub, rg, ns, topic, name string) (*egprov.NamespaceSubscription, error)
	DeleteNamespaceSubscription(ctx context.Context, sub, rg, ns, topic, name string) bool
	ListNamespaceSubscriptions(sub, rg, ns, topic string) ([]*egprov.NamespaceSubscription, error)
}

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

		h.listNamespaces(w, &np)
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
		ns, err := h.namespaces.GetNamespace(np.sub, np.rg, np.name)
		if err != nil {
			writeNamespaceNotFound(w, np)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, namespaceToJSON(ns))
	case http.MethodDelete:
		writeDeleteStatus(w, h.namespaces.DeleteNamespace(r.Context(), np.sub, np.rg, np.name))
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

	ns, created := h.namespaces.PutNamespace(&egprov.Namespace{
		Subscription: np.sub, ResourceGroup: np.rg, Name: np.name, Location: body.Location,
		Tags: tagsFromPtr(body.Tags), Sku: body.Sku, Identity: body.Identity, Properties: body.Properties,
	})

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, namespaceToJSON(ns))
}

// patchNamespace applies Namespaces.Update: tags are replaced when sent, sku and
// identity replaced, and properties merged key by key.
func (h *Handler) patchNamespace(w http.ResponseWriter, r *http.Request, np *nsPath) {
	cur, err := h.namespaces.GetNamespace(np.sub, np.rg, np.name)
	if err != nil {
		writeNamespaceNotFound(w, np)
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

	ns, _ := h.namespaces.PutNamespace(cur)
	azurearm.WriteJSON(w, http.StatusOK, namespaceToJSON(ns))
}

func (h *Handler) listNamespaces(w http.ResponseWriter, np *nsPath) {
	list := h.namespaces.ListNamespaces(np.sub, np.rg)

	out := make([]namespaceJSON, 0, len(list))
	for _, ns := range list {
		out = append(out, namespaceToJSON(ns))
	}

	writeList(w, out)
}

// serveNamespaceKeys serves Namespaces.ListSharedAccessKeys and RegenerateKey.
func (h *Handler) serveNamespaceKeys(w http.ResponseWriter, r *http.Request, np *nsPath, action string) {
	var (
		k1, k2 string
		err    error
	)

	switch action {
	case actionListKeys:
		k1, k2, err = h.namespaces.NamespaceKeys(np.sub, np.rg, np.name)
	case actionRegenerateKey:
		var body regenerateKeyRequest
		if !azurearm.DecodeJSON(w, r, &body) {
			return
		}

		_, gerr := h.namespaces.GetNamespace(np.sub, np.rg, np.name)
		if gerr == nil && body.KeyName != ebdriver.EventGridKey1 && body.KeyName != ebdriver.EventGridKey2 {
			azurearm.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "keyName must be key1 or key2"))
			return
		}

		k1, k2, err = h.namespaces.RegenerateNamespaceKey(np.sub, np.rg, np.name, body.KeyName)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "unsupported Event Grid namespace action"))
		return
	}

	if err != nil {
		writeNamespaceNotFound(w, np)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, topicSharedAccessKeys{Key1: k1, Key2: k2})
}

func namespaceToJSON(ns *egprov.Namespace) namespaceJSON {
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

func writeNamespaceNotFound(w http.ResponseWriter, np *nsPath) {
	azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, azurearm.ResourceNotFoundMessage(namespaceResourceType+"/"+np.name, np.rg)))
}

// writeParentNotFound answers a child write whose parent does not exist, with
// ARM's ParentResourceNotFound.
func writeParentNotFound(w http.ResponseWriter, childType, parentID string) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonParentResourceNotFound,
		"Failed to perform 'write' on resource(s) of type '"+childType+
			"', because the parent resource '"+parentID+"' could not be found."))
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
