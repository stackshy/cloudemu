package eventgrid

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// topicRegenerateKeyRequest is the Topics.RegenerateKey request body
// (armeventgrid.TopicRegenerateKeyRequest).
type topicRegenerateKeyRequest struct {
	KeyName string `json:"keyName"`
}

// eventSubscriptionJSON is the ARM EventSubscription resource shape. The
// properties are stored and echoed verbatim so the caller's destination/filter
// round-trip losslessly through the eventbus driver's rule model.
type eventSubscriptionJSON struct {
	ID         string          `json:"id,omitempty"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Properties json.RawMessage `json:"properties,omitempty"`
}

type eventSubscriptionListResult struct {
	Value []eventSubscriptionJSON `json:"value"`
}

// topicKey derives a deterministic topic shared access key. gen bumps on each
// regeneration so a rotated key differs from its predecessor.
func topicKey(topicName, which string, gen int) string {
	sum := sha256.Sum256([]byte("eventgrid" + "\x00" + topicName + "\x00" + which + "\x00" + strconv.Itoa(gen)))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// topicKeysFor returns the current key1/key2 for a topic at their present
// generations. The caller must hold at least a read lock.
func (h *Handler) topicKeysFor(rp *azurearm.ResourcePath) topicSharedAccessKeys {
	gens := h.topicKeyGens[storeKey(rp.Subscription, rp.ResourceGroup, rp.ResourceName)]

	g1, g2 := 0, 0
	if gens != nil {
		g1, g2 = gens.key1Gen, gens.key2Gen
	}

	return topicSharedAccessKeys{
		Key1: topicKey(rp.ResourceName, keyName1, g1),
		Key2: topicKey(rp.ResourceName, keyName2, g2),
	}
}

// listTopicKeys serves Topics.ListSharedAccessKeys.
func (h *Handler) listTopicKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.bus.GetEventBus(r.Context(), rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.mu.RLock()
	keys := h.topicKeysFor(rp)
	h.mu.RUnlock()

	azurearm.WriteJSON(w, http.StatusOK, keys)
}

// regenerateTopicKey serves Topics.RegenerateKey: it bumps the requested key's
// generation (leaving the other untouched) and returns the refreshed keys.
func (h *Handler) regenerateTopicKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.bus.GetEventBus(r.Context(), rp.ResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var body topicRegenerateKeyRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	h.mu.Lock()

	key := storeKey(rp.Subscription, rp.ResourceGroup, rp.ResourceName)

	gens := h.topicKeyGens[key]
	if gens == nil {
		gens = &topicKeyGens{}
		h.topicKeyGens[key] = gens
	}

	switch body.KeyName {
	case keyName1:
		gens.key1Gen++
	case keyName2:
		gens.key2Gen++
	default:
		h.mu.Unlock()
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidParameter", "keyName must be key1 or key2")

		return
	}

	keys := h.topicKeysFor(rp)
	h.mu.Unlock()

	azurearm.WriteJSON(w, http.StatusOK, keys)
}

// enrichSubscriptionProperties parses stored properties, stamps the read-only
// topic id and provisioning state, fills the read-only Event Grid defaults the
// caller omitted (retryPolicy, eventDeliverySchema), and re-marshals. When props
// is empty a minimal object with just those read-only fields is produced.
func enrichSubscriptionProperties(props []byte, topicID string) json.RawMessage {
	obj := map[string]any{}
	if len(props) > 0 {
		_ = json.Unmarshal(props, &obj)
	}

	obj["topic"] = topicID
	obj["provisioningState"] = subscriptionProvisionedGood
	stampSubscriptionDefaults(obj)

	out, err := json.Marshal(obj)
	if err != nil {
		return props
	}

	return out
}

// stampSubscriptionDefaults fills the read-only defaults Event Grid reports for
// an event subscription when the caller did not set them: eventDeliverySchema
// (EventGridSchema) and a retryPolicy of 30 delivery attempts / 1440-minute
// event TTL. Caller-supplied values are preserved; only absent fields are
// filled, matching real Azure's GET response, so a subscription created with an
// explicit retry policy or delivery schema round-trips unchanged while one
// created without still reports the documented defaults.
func stampSubscriptionDefaults(obj map[string]any) {
	if _, ok := obj["eventDeliverySchema"]; !ok {
		obj["eventDeliverySchema"] = defaultEventDeliverySchema
	}

	obj["retryPolicy"] = retryPolicyWithDefaults(obj["retryPolicy"])
	obj["filter"] = filterWithDefaults(obj["filter"])
}

// filterWithDefaults returns the filter to report. Event Grid always reports
// subjectBeginsWith and subjectEndsWith, as "" when unset; azurerm reads an
// absent pair as a configured subject_filter block and plans a diff.
func filterWithDefaults(existing any) map[string]any {
	f, _ := existing.(map[string]any)
	if f == nil {
		f = map[string]any{}
	}

	for _, k := range []string{"subjectBeginsWith", "subjectEndsWith"} {
		if _, ok := f[k]; !ok {
			f[k] = ""
		}
	}

	return f
}

// retryPolicyWithDefaults returns the retry policy to report: the caller's, with
// each unset field filled from Event Grid's defaults (30 attempts, 1440-minute
// TTL). A missing or non-object retryPolicy yields the full default policy.
func retryPolicyWithDefaults(existing any) map[string]any {
	rp, _ := existing.(map[string]any)
	if rp == nil {
		rp = map[string]any{}
	}

	if _, ok := rp["maxDeliveryAttempts"]; !ok {
		rp["maxDeliveryAttempts"] = defaultMaxDeliveryAttempts
	}

	if _, ok := rp["eventTimeToLiveInMinutes"]; !ok {
		rp["eventTimeToLiveInMinutes"] = defaultEventTTLMinutes
	}

	return rp
}

func subscriptionID(rp *azurearm.ResourcePath) string {
	return azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeTopics, rp.ResourceName) +
		"/" + subEventSubscriptions + "/" + rp.SubResourceName
}

func topicID(rp *azurearm.ResourcePath) string {
	return azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeTopics, rp.ResourceName)
}

// extensionFormKey marks a request that addressed a topic event subscription
// through the extension form {topic}/providers/Microsoft.EventGrid/eventSubscriptions.
type extensionFormKey struct{}

// withExtensionForm marks r as an extension-form request.
func withExtensionForm(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), extensionFormKey{}, true))
}

// toEventSubscriptionJSON renders a topic event subscription. Real Azure answers
// the direct form (.../topics/{t}/eventSubscriptions/{s}) with that id and type
// Microsoft.EventGrid/topics/eventSubscriptions, and the extension form with the
// extension id and type Microsoft.EventGrid/eventSubscriptions.
func toEventSubscriptionJSON(r *http.Request, rp *azurearm.ResourcePath, rule *ebdriver.Rule) eventSubscriptionJSON {
	out := eventSubscriptionJSON{
		ID:         subscriptionID(rp),
		Name:       rp.SubResourceName,
		Type:       subscriptionResourceType,
		Properties: enrichSubscriptionProperties([]byte(rule.Description), topicID(rp)),
	}

	if ext, _ := r.Context().Value(extensionFormKey{}).(bool); ext {
		out.ID = topicID(rp) + "/providers/" + providerName + "/" + subEventSubscriptions + "/" + rp.SubResourceName
		out.Type = scopedSubscriptionResourceType
	}

	return out
}

// createOrUpdateEventSubscription maps TopicEventSubscriptions.CreateOrUpdate
// onto the eventbus driver's rule model, stashing the raw properties JSON so it
// round-trips unchanged.
func (h *Handler) createOrUpdateEventSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body struct {
		Properties json.RawMessage `json:"properties"`
	}

	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	cfg := &ebdriver.RuleConfig{
		Name:        rp.SubResourceName,
		EventBus:    rp.ResourceName,
		Description: string(body.Properties),
		State:       "ENABLED",
	}

	rule, err := h.bus.PutRule(r.Context(), cfg)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusCreated, toEventSubscriptionJSON(r, rp, rule))
}

// mergeRawProperties overlays the top-level keys of patch onto existing,
// returning the merged properties JSON. Keys absent from patch are preserved
// (partial-merge PATCH semantics, no nil-mask data loss); keys present in patch
// replace their prior value. An empty patch leaves existing untouched. This
// covers the EventSubscriptionUpdateParameters fields (destination, filter,
// labels, deadLetterDestination, retryPolicy, eventDeliverySchema) without
// enumerating them, and preserves any unknown fields the caller round-trips.
func mergeRawProperties(existing, patch json.RawMessage) json.RawMessage {
	if len(patch) == 0 {
		return existing
	}

	base := map[string]json.RawMessage{}
	if len(existing) > 0 {
		_ = json.Unmarshal(existing, &base)
	}

	over := map[string]json.RawMessage{}
	if err := json.Unmarshal(patch, &over); err != nil {
		return existing
	}

	for k, v := range over {
		base[k] = v
	}

	out, err := json.Marshal(base)
	if err != nil {
		return existing
	}

	return out
}

// updateEventSubscription maps TopicEventSubscriptions.Update (PATCH) onto the
// rule model: it merges the supplied fields onto the stored properties,
// preserving fields the caller omitted, and re-stores the subscription (200).
// The SDK's EventSubscriptionUpdateParameters marshals its fields (destination,
// filter, labels, deadLetterDestination, retryPolicy, eventDeliverySchema) at
// the top level, with no "properties" wrapper, matching the shape stored for the
// subscription, so the whole body is merged. 404 when the subscription does not
// exist, before any write.
func (h *Handler) updateEventSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existing, err := h.bus.GetRule(r.Context(), rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	var patch json.RawMessage
	if !azurearm.DecodeJSON(w, r, &patch) {
		return
	}

	merged := mergeRawProperties(json.RawMessage(existing.Description), patch)

	cfg := &ebdriver.RuleConfig{
		Name:        rp.SubResourceName,
		EventBus:    rp.ResourceName,
		Description: string(merged),
		State:       existing.State,
	}

	rule, perr := h.bus.PutRule(r.Context(), cfg)
	if perr != nil {
		azurearm.WriteCErr(w, perr)
		return
	}

	// The armeventgrid Update LRO poller accepts only 201 for event
	// subscriptions; the terminal provisioningState completes it inline.
	azurearm.WriteJSON(w, http.StatusCreated, toEventSubscriptionJSON(r, rp, rule))
}

func (h *Handler) getEventSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	rule, err := h.bus.GetRule(r.Context(), rp.ResourceName, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toEventSubscriptionJSON(r, rp, rule))
}

// deleteEventSubscription removes the subscription. Delete is idempotent,
// matching real ARM and every other delete path in this package: deleting an
// already-absent subscription (or one whose topic is already gone) still
// succeeds rather than surfacing the driver's NotFound. The SDK's BeginDelete
// LRO completes on a 200 first response.
func (h *Handler) deleteEventSubscription(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if err := h.bus.DeleteRule(r.Context(), rp.ResourceName, rp.SubResourceName); err != nil && !cerrors.IsNotFound(err) {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listEventSubscriptions(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	rules, err := h.bus.ListRules(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]eventSubscriptionJSON, 0, len(rules))
	for i := range rules {
		sub := *rp
		sub.SubResourceName = rules[i].Name
		out = append(out, toEventSubscriptionJSON(r, &sub, &rules[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, eventSubscriptionListResult{Value: out})
}

// topicPublishKeys returns the current shared access keys of the topic info
// describes, for the data-plane publish endpoint.
func (h *Handler) topicPublishKeys(info *ebdriver.EventBusInfo) []string {
	rp, ok := azurearm.ParsePath(info.ARN)
	if !ok {
		rp = azurearm.ResourcePath{ResourceName: info.Name}
	}

	rp.ResourceName = info.Name

	h.mu.RLock()
	keys := h.topicKeysFor(&rp)
	h.mu.RUnlock()

	return []string{keys.Key1, keys.Key2}
}
