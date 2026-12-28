package eventgrid

import (
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// Queue defaults Event Grid applies to a namespace subscription.
const (
	defaultLockSeconds      = 60
	defaultMaxDeliveryCount = 10
)

// childJSON is the ARM shape of a namespace topic or topic event subscription.
type childJSON struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Properties json.RawMessage `json:"properties"`
}

// serveNamespaceTopicPath routes topics[/{t}[/listKeys|regenerateKey|eventSubscriptions[/{s}]]].
func (h *Handler) serveNamespaceTopicPath(w http.ResponseWriter, r *http.Request, np *nsPath) {
	rest := np.rest[1:]

	switch {
	case len(rest) == 0:
		h.listNamespaceTopics(w, r, np)
	case len(rest) == 1:
		h.serveNamespaceTopic(w, r, np, rest[0])
	case len(rest) == 2 && r.Method == http.MethodPost && !strings.EqualFold(rest[1], subEventSubscriptions):
		h.serveNamespaceTopicKeys(w, r, np, rest[0], rest[1])
	case len(rest) == 2 && strings.EqualFold(rest[1], subEventSubscriptions):
		h.listNamespaceSubscriptions(w, r, np, rest[0])
	case len(rest) == 3 && strings.EqualFold(rest[1], subEventSubscriptions):
		h.serveNamespaceSubscription(w, r, np, rest[0], rest[2])
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath,
			"unsupported Event Grid namespace topic sub-resource"))
	}
}

func (np *nsPath) topicID(topic string) string {
	return np.id() + "/" + segTopics + "/" + topic
}

func (h *Handler) serveNamespaceTopic(w http.ResponseWriter, r *http.Request, np *nsPath, topic string) {
	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		h.putNamespaceTopic(w, r, np, topic)
	case http.MethodGet:
		t, err := h.namespaces.GetNamespaceTopic(r.Context(), np.ref(), topic)
		if err != nil {
			writeChildError(w, err, namespaceTopicType, np.topicID(topic))
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, namespaceTopicJSON(np, t.Name, t.Properties))
	case http.MethodDelete:
		existed, err := h.namespaces.DeleteNamespaceTopic(r.Context(), np.ref(), topic)
		writeDeleted(w, existed, err)
	default:
		writeMethodNotAllowed(w)
	}
}

// putNamespaceTopic serves CreateOrUpdate (PUT) and Update (PATCH, properties
// merged onto the stored ones).
func (h *Handler) putNamespaceTopic(w http.ResponseWriter, r *http.Request, np *nsPath, topic string) {
	var body struct {
		Properties json.RawMessage `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	props := body.Properties

	if r.Method == http.MethodPatch {
		cur, err := h.namespaces.GetNamespaceTopic(r.Context(), np.ref(), topic)
		if err != nil {
			writeChildError(w, err, namespaceTopicType, np.topicID(topic))
			return
		}

		props = ebdriver.MergeEventGridProperties(cur.Properties, body.Properties)
	}

	t, created, err := h.namespaces.PutNamespaceTopic(r.Context(), np.ref(), topic, props)
	if err != nil {
		writeChildWriteError(w, err, "namespaces/topics", np.id())
		return
	}

	azurearm.WriteJSON(w, createdStatus(created && r.Method == http.MethodPut), namespaceTopicJSON(np, t.Name, t.Properties))
}

func (h *Handler) listNamespaceTopics(w http.ResponseWriter, r *http.Request, np *nsPath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	topics, err := h.namespaces.ListNamespaceTopics(r.Context(), np.ref())
	if err != nil {
		writeNamespaceError(w, np, err)
		return
	}

	out := make([]childJSON, 0, len(topics))
	for _, t := range topics {
		out = append(out, namespaceTopicJSON(np, t.Name, t.Properties))
	}

	writeList(w, out)
}

// serveNamespaceTopicKeys serves NamespaceTopics.ListSharedAccessKeys and
// RegenerateKey. A namespace topic authenticates with its namespace's keys.
func (h *Handler) serveNamespaceTopicKeys(w http.ResponseWriter, r *http.Request, np *nsPath, topic, action string) {
	if _, err := h.namespaces.GetNamespaceTopic(r.Context(), np.ref(), topic); err != nil {
		writeChildError(w, err, namespaceTopicType, np.topicID(topic))
		return
	}

	h.serveNamespaceKeys(w, r, np, action)
}

func (h *Handler) serveNamespaceSubscription(w http.ResponseWriter, r *http.Request, np *nsPath, topic, name string) {
	subID := np.topicID(topic) + "/" + subEventSubscriptions + "/" + name

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		h.putNamespaceSubscription(w, r, np, topic, name)
	case http.MethodGet:
		es, err := h.namespaces.GetNamespaceSubscription(r.Context(), np.ref(), topic, name)
		if err != nil {
			writeChildError(w, err, namespaceSubscriptionType, subID)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, namespaceSubscriptionJSON(np, topic, es.Name, es.Properties))
	case http.MethodDelete:
		existed, err := h.namespaces.DeleteNamespaceSubscription(r.Context(), np.ref(), topic, name)
		writeDeleted(w, existed, err)
	default:
		writeMethodNotAllowed(w)
	}
}

// putNamespaceSubscription serves CreateOrUpdate (PUT) and Update (PATCH,
// properties merged onto the stored ones).
func (h *Handler) putNamespaceSubscription(w http.ResponseWriter, r *http.Request, np *nsPath, topic, name string) {
	var body struct {
		Properties json.RawMessage `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	props := body.Properties

	if r.Method == http.MethodPatch {
		cur, err := h.namespaces.GetNamespaceSubscription(r.Context(), np.ref(), topic, name)
		if err != nil {
			writeChildError(w, err, namespaceSubscriptionType, np.topicID(topic)+"/"+subEventSubscriptions+"/"+name)
			return
		}

		props = ebdriver.MergeEventGridProperties(cur.Properties, body.Properties)
	}

	es, created, err := h.namespaces.PutNamespaceSubscription(r.Context(), np.ref(), topic, name, props)
	if err != nil {
		writeChildWriteError(w, err, "namespaces/topics/eventSubscriptions", np.topicID(topic))
		return
	}

	azurearm.WriteJSON(w, createdStatus(created && r.Method == http.MethodPut),
		namespaceSubscriptionJSON(np, topic, es.Name, es.Properties))
}

func (h *Handler) listNamespaceSubscriptions(w http.ResponseWriter, r *http.Request, np *nsPath, topic string) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	subs, err := h.namespaces.ListNamespaceSubscriptions(r.Context(), np.ref(), topic)
	if err != nil {
		writeChildError(w, err, namespaceTopicType, np.topicID(topic))
		return
	}

	out := make([]childJSON, 0, len(subs))
	for _, es := range subs {
		out = append(out, namespaceSubscriptionJSON(np, topic, es.Name, es.Properties))
	}

	writeList(w, out)
}

func namespaceTopicJSON(np *nsPath, name string, raw json.RawMessage) childJSON {
	props := decodeProps(raw)
	props["provisioningState"] = provisioningSucceeded
	setDefault(props, "publisherType", "Custom")
	setDefault(props, "inputSchema", inputSchemaCloudEvents)
	setDefault(props, "eventRetentionInDays", 1)

	out, _ := json.Marshal(props)

	return childJSON{ID: np.topicID(name), Name: name, Type: namespaceTopicType, Properties: out}
}

func namespaceSubscriptionJSON(np *nsPath, topic, name string, raw json.RawMessage) childJSON {
	props := decodeProps(raw)
	props["provisioningState"] = provisioningSucceeded
	setDefault(props, "eventDeliverySchema", inputSchemaCloudEvents)

	dc, _ := props["deliveryConfiguration"].(map[string]any)
	if dc == nil {
		dc = map[string]any{}
	}

	setDefault(dc, "deliveryMode", "Queue")

	if dc["deliveryMode"] == "Queue" {
		q, _ := dc["queue"].(map[string]any)
		if q == nil {
			q = map[string]any{}
		}

		setDefault(q, "receiveLockDurationInSeconds", defaultLockSeconds)
		setDefault(q, "maxDeliveryCount", defaultMaxDeliveryCount)
		setDefault(q, "eventTimeToLive", "P1D")
		dc["queue"] = q
	}

	props["deliveryConfiguration"] = dc

	out, _ := json.Marshal(props)

	return childJSON{
		ID:         np.topicID(topic) + "/" + subEventSubscriptions + "/" + name,
		Name:       name,
		Type:       namespaceSubscriptionType,
		Properties: out,
	}
}

func decodeProps(raw json.RawMessage) map[string]any {
	props := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &props)
	}

	return props
}

func createdStatus(created bool) int {
	if created {
		return http.StatusCreated
	}

	return http.StatusOK
}

// writeChildError answers a failed read of a child resource: ARM's message for
// an absent one, any other error as it is.
func writeChildError(w http.ResponseWriter, err error, typ, id string) {
	if cerrors.IsNotFound(err) {
		writeChildNotFound(w, typ, id)
		return
	}

	azurearm.WriteCErr(w, err)
}

// writeChildNotFound answers a read of a missing child resource.
func writeChildNotFound(w http.ResponseWriter, typ, id string) {
	azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "The Resource '"+typ+"' with id '"+id+"' was not found."))
}
