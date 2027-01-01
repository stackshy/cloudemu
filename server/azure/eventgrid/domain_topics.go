package eventgrid

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	domainTopicResourceType      = "Microsoft.EventGrid/domains/topics"
	domainTopicProvisioningState = "Succeeded"
)

// domainTopicJSON is the ARM DomainTopic resource shape
// (armeventgrid.DomainTopic): id/name/type plus a provisioningState-only
// properties object: a domain topic carries no other configurable state.
type domainTopicJSON struct {
	ID         string                 `json:"id,omitempty"`
	Name       string                 `json:"name"`
	Type       string                 `json:"type"`
	Properties *domainTopicProperties `json:"properties,omitempty"`
}

type domainTopicProperties struct {
	ProvisioningState string `json:"provisioningState,omitempty"`
}

type domainTopicListResult struct {
	Value []domainTopicJSON `json:"value"`
}

func domainTopicID(rp *azurearm.ResourcePath) string {
	return domainID(rp) + "/" + typeTopics + "/" + rp.SubResourceName
}

func domainTopicJSONFor(rp *azurearm.ResourcePath) domainTopicJSON {
	return domainTopicJSON{
		ID:         domainTopicID(rp),
		Name:       rp.SubResourceName,
		Type:       domainTopicResourceType,
		Properties: &domainTopicProperties{ProvisioningState: domainTopicProvisioningState},
	}
}

// serveDomainTopics routes .../domains/{domain}/topics[/{topicName}].
func (h *Handler) serveDomainTopics(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, childMaxDepth) {
		return
	}

	if rp.SubResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listDomainTopics(w, r, rp)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateDomainTopic(w, r, rp)
	case http.MethodGet:
		h.getDomainTopic(w, r, rp)
	case http.MethodDelete:
		h.deleteDomainTopic(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

// createOrUpdateDomainTopic requires the parent domain to already exist:
// real Event Grid answers ParentResourceNotFound (404) for a domain topic
// created under an absent domain.
func (h *Handler) createOrUpdateDomainTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	err := h.grid.PutDomainTopic(r.Context(), gridRef(rp), rp.SubResourceName)

	switch {
	case cerrors.IsNotFound(err):
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonParentResourceNotFound))
	case err != nil:
		azurearm.WriteCErr(w, err)
	default:
		// 201 with a terminal provisioningState completes the SDK's LRO poller on
		// the first response.
		azurearm.WriteJSON(w, http.StatusCreated, domainTopicJSONFor(rp))
	}
}

func (h *Handler) getDomainTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if err := h.grid.GetDomainTopic(r.Context(), gridRef(rp), rp.SubResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, domainTopicJSONFor(rp))
}

// deleteDomainTopic is idempotent, matching real ARM delete semantics: a
// delete of an already-missing domain topic (or one under a missing domain)
// still completes 200.
func (h *Handler) deleteDomainTopic(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if _, err := h.grid.DeleteDomainTopic(r.Context(), gridRef(rp), rp.SubResourceName); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// The SDK's BeginDelete LRO completes on a 200 first response.
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listDomainTopics(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	names, err := h.grid.ListDomainTopics(r.Context(), gridRef(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]domainTopicJSON, 0, len(names))

	for _, name := range names {
		scoped := *rp
		scoped.SubResourceName = name
		out = append(out, domainTopicJSONFor(&scoped))
	}

	azurearm.WriteJSON(w, http.StatusOK, domainTopicListResult{Value: out})
}
