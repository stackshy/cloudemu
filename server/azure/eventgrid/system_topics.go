package eventgrid

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	systemTopicResourceType         = "Microsoft.EventGrid/systemTopics"
	systemTopicSubscriptionType     = "Microsoft.EventGrid/systemTopics/eventSubscriptions"
	systemTopicProvisioningState    = "Succeeded"
	systemTopicSubProvisioningState = "Succeeded"
)

// systemTopicJSON is the ARM SystemTopic resource shape (armeventgrid.SystemTopic).
type systemTopicJSON struct {
	ID         string                 `json:"id,omitempty"`
	Name       string                 `json:"name"`
	Type       string                 `json:"type"`
	Location   string                 `json:"location"`
	Tags       map[string]*string     `json:"tags,omitempty"`
	Properties *systemTopicProperties `json:"properties,omitempty"`
}

type systemTopicProperties struct {
	Source            string `json:"source,omitempty"`
	TopicType         string `json:"topicType,omitempty"`
	MetricResourceID  string `json:"metricResourceId,omitempty"`
	ProvisioningState string `json:"provisioningState,omitempty"`
}

type systemTopicListResult struct {
	Value []systemTopicJSON `json:"value"`
}

func systemTopicID(rp *azurearm.ResourcePath) string {
	return azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeSystemTopics, rp.ResourceName)
}

// toSystemTopicJSON renders t. The id takes the names of the request path rp.
func toSystemTopicJSON(rp *azurearm.ResourcePath, t *ebdriver.EventGridSystemTopic) systemTopicJSON {
	id := systemTopicID(rp)

	return systemTopicJSON{
		ID:       id,
		Name:     t.Name,
		Type:     systemTopicResourceType,
		Location: t.Location,
		Tags:     tagsToPtr(t.Tags),
		Properties: &systemTopicProperties{
			Source:            t.Source,
			TopicType:         t.TopicType,
			MetricResourceID:  id,
			ProvisioningState: systemTopicProvisioningState,
		},
	}
}

// serveSystemTopics routes .../systemTopics[/{name}[/eventSubscriptions[/{sub}]]].
func (h *Handler) serveSystemTopics(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listSystemTopics(w, r, rp)

		return
	}

	switch rp.SubResource {
	case "":
		h.serveSystemTopicResource(w, r, rp)
	case subEventSubscriptions:
		h.serveSystemTopicSubscription(w, r, rp)
	default:
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidPath", "unsupported system topic sub-resource")
	}
}

func (h *Handler) serveSystemTopicResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateSystemTopic(w, r, rp)
	case http.MethodPatch:
		h.updateSystemTopic(w, r, rp)
	case http.MethodGet:
		h.getSystemTopic(w, r, rp)
	case http.MethodDelete:
		h.deleteSystemTopic(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) createOrUpdateSystemTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body systemTopicJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	if body.Properties != nil && isResourceScoped(body.Properties.Source) &&
		h.writeIfResourceMissing(w, r, body.Properties.Source) {
		return
	}

	in := ebdriver.EventGridSystemTopicInput{Location: body.Location, Tags: tagsFromPtr(body.Tags)}
	if body.Properties != nil {
		in.Source, in.TopicType = body.Properties.Source, body.Properties.TopicType
	}

	// 201 with a terminal provisioningState completes the SDK's LRO poller on
	// the first response.
	t, err := h.grid.CreateOrUpdateSystemTopic(r.Context(), gridRef(rp), in)
	writeSystemTopic(w, rp, http.StatusCreated, t, err)
}

// writeSystemTopic answers with t, or with the error of the call that returned
// it.
func writeSystemTopic(w http.ResponseWriter, rp *azurearm.ResourcePath, status int, t *ebdriver.EventGridSystemTopic, err error) {
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, status, toSystemTopicJSON(rp, t))
}

// systemTopicUpdateJSON is the SystemTopics.Update (PATCH) request body: mutable
// tags. Identity and source are not changed here.
type systemTopicUpdateJSON struct {
	Tags map[string]*string `json:"tags,omitempty"`
}

// updateSystemTopic serves SystemTopics.Update (PATCH). A body without tags
// changes nothing.
func (h *Handler) updateSystemTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body systemTopicUpdateJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	var (
		t   *ebdriver.EventGridSystemTopic
		err error
	)

	if body.Tags == nil {
		t, err = h.grid.GetSystemTopic(r.Context(), gridRef(rp))
	} else {
		t, err = h.grid.SetSystemTopicTags(r.Context(), gridRef(rp), tagsFromPtr(body.Tags))
	}

	// 201 with a terminal provisioningState completes the SDK's Update LRO
	// poller on the first response (the poller accepts 200 or 201).
	writeSystemTopic(w, rp, http.StatusCreated, t, err)
}

func (h *Handler) getSystemTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	t, err := h.grid.GetSystemTopic(r.Context(), gridRef(rp))
	writeSystemTopic(w, rp, http.StatusOK, t, err)
}

func (h *Handler) deleteSystemTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.grid.DeleteSystemTopic(r.Context(), gridRef(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

func (h *Handler) listSystemTopics(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	topics, err := h.grid.ListSystemTopics(r.Context(), rp.Subscription, rp.ResourceGroup)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]systemTopicJSON, 0, len(topics))
	for i := range topics {
		out = append(out, toSystemTopicJSON(listedPath(rp, topics[i].ResourceGroup, topics[i].Name), &topics[i]))
	}

	azurearm.WriteJSON(w, http.StatusOK, systemTopicListResult{Value: out})
}
