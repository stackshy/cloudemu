package eventgrid

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	domainResourceType      = "Microsoft.EventGrid/domains"
	domainProvisioningState = "Succeeded"
	subActionListKeys       = "listKeys"
	subActionRegenerateKey  = "regenerateKey"
)

type domainJSON struct {
	ID         string             `json:"id,omitempty"`
	Name       string             `json:"name"`
	Type       string             `json:"type"`
	Location   string             `json:"location"`
	Tags       map[string]*string `json:"tags,omitempty"`
	Properties *domainProperties  `json:"properties,omitempty"`
}

type domainProperties struct {
	Endpoint            string `json:"endpoint,omitempty"`
	MetricResourceID    string `json:"metricResourceId,omitempty"`
	ProvisioningState   string `json:"provisioningState,omitempty"`
	InputSchema         string `json:"inputSchema,omitempty"`
	PublicNetworkAccess string `json:"publicNetworkAccess,omitempty"`
}

func domainID(rp *azurearm.ResourcePath) string {
	return azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeDomains, rp.ResourceName)
}

// domainInputSchemaFromBody reads the caller's requested InputSchema off a
// Domains CreateOrUpdate body (empty when properties are omitted).
func domainInputSchemaFromBody(body *domainJSON) string {
	if body.Properties == nil {
		return ""
	}

	return body.Properties.InputSchema
}

// domainPublicNetworkAccessFromBody reads the caller's requested
// PublicNetworkAccess off a Domains CreateOrUpdate body (empty when omitted).
func domainPublicNetworkAccessFromBody(body *domainJSON) string {
	if body.Properties == nil {
		return ""
	}

	return body.Properties.PublicNetworkAccess
}

// toDomainJSON renders d. The id takes the names of the request path rp.
func toDomainJSON(rp *azurearm.ResourcePath, d *ebdriver.EventGridDomain) domainJSON {
	id := domainID(rp)

	return domainJSON{
		ID:       id,
		Name:     d.Name,
		Type:     domainResourceType,
		Location: d.Location,
		Tags:     tagsToPtr(d.Tags),
		Properties: &domainProperties{
			Endpoint:            topicEndpoint(d.Name, d.Location),
			MetricResourceID:    id,
			ProvisioningState:   domainProvisioningState,
			InputSchema:         d.InputSchema,
			PublicNetworkAccess: d.PublicNetworkAccess,
		},
	}
}

// serveDomains routes .../domains[/{name}[/{listKeys|regenerateKey}]].
func (h *Handler) serveDomains(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if rp.ResourceName == "" {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w)
			return
		}

		h.listDomains(w, r, rp)

		return
	}

	switch rp.SubResource {
	case "":
		h.serveDomainResource(w, r, rp)
	case subActionListKeys:
		h.listDomainKeys(w, r, rp)
	case subActionRegenerateKey:
		h.regenerateDomainKey(w, r, rp)
	case typeTopics:
		// domains/{domain}/topics[/{topicName}]: DomainTopics, a distinct
		// sub-resource from the top-level Microsoft.EventGrid/topics
		// collection sharing the same "topics" path segment.
		h.serveDomainTopics(w, r, rp)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidPath, "unsupported domain sub-resource"))
	}
}

func (h *Handler) serveDomainResource(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch r.Method {
	case http.MethodPut:
		h.createOrUpdateDomain(w, r, rp)
	case http.MethodPatch:
		h.updateDomain(w, r, rp)
	case http.MethodGet:
		h.getDomain(w, r, rp)
	case http.MethodDelete:
		h.deleteDomain(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) createOrUpdateDomain(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body domainJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	d, err := h.grid.CreateOrUpdateDomain(r.Context(), gridRef(rp), ebdriver.EventGridDomainInput{
		Location:            body.Location,
		Tags:                tagsFromPtr(body.Tags),
		InputSchema:         domainInputSchemaFromBody(&body),
		PublicNetworkAccess: domainPublicNetworkAccessFromBody(&body),
	})
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// Domains.CreateOrUpdate accepts only 201; the terminal provisioningState
	// completes the SDK's LRO poller on the first response.
	azurearm.WriteJSON(w, http.StatusCreated, toDomainJSON(rp, d))
}

// domainUpdateJSON is the Domains.Update (PATCH) request body: mutable tags plus
// mutable properties (publicNetworkAccess). Input schema is immutable, matching
// real Event Grid.
type domainUpdateJSON struct {
	Tags       map[string]*string `json:"tags,omitempty"`
	Properties *struct {
		PublicNetworkAccess string `json:"publicNetworkAccess,omitempty"`
	} `json:"properties,omitempty"`
}

// updateDomain serves Domains.Update (PATCH).
func (h *Handler) updateDomain(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body domainUpdateJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	in := ebdriver.EventGridDomainInput{Tags: tagsPatch(body.Tags)}
	if body.Properties != nil {
		in.PublicNetworkAccess = body.Properties.PublicNetworkAccess
	}

	d, err := h.grid.UpdateDomain(r.Context(), gridRef(rp), in)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	// 201 with a terminal provisioningState completes the SDK's Update LRO
	// poller on the first response (the poller accepts 200 or 201).
	azurearm.WriteJSON(w, http.StatusCreated, toDomainJSON(rp, d))
}

func (h *Handler) getDomain(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	d, err := h.grid.GetDomain(r.Context(), gridRef(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toDomainJSON(rp, d))
}

func (h *Handler) deleteDomain(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	existed, err := h.grid.DeleteDomain(r.Context(), gridRef(rp))
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	writeDeleteStatus(w, existed)
}

func (h *Handler) listDomains(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	domains, err := h.grid.ListDomains(r.Context(), rp.Subscription, rp.ResourceGroup)
	writeResources(w, domains, err, func(d *ebdriver.EventGridDomain) domainJSON {
		return toDomainJSON(listedPath(rp, d.ResourceGroup, d.Name), d)
	})
}

// writeResources answers a list call with the ARM form of items.
func writeResources[T, J any](w http.ResponseWriter, items []T, err error, view func(item *T) J) {
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]J, 0, len(items))
	for i := range items {
		out = append(out, view(&items[i]))
	}

	writeList(w, out)
}

// listedPath returns the path of one resource of the list at rp. A
// subscription-wide list has no resource group in its own path.
func listedPath(rp *azurearm.ResourcePath, resourceGroup, name string) *azurearm.ResourcePath {
	out := *rp
	out.ResourceGroup, out.ResourceName = resourceGroup, name

	return &out
}

func (h *Handler) listDomainKeys(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	keys, err := h.grid.DomainKeys(r.Context(), gridRef(rp))
	writeKeys(w, keys, err)
}

func (h *Handler) regenerateDomainKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w)
		return
	}

	var body regenerateKeyRequest
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	keys, err := h.grid.RegenerateDomainKey(r.Context(), gridRef(rp), body.KeyName)
	writeKeys(w, keys, err)
}
