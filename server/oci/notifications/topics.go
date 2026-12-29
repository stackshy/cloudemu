package notifications

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// serveTopics routes the topic collection, a single topic, its message
// endpoint and its compartment move.
func (h *Handler) serveTopics(w http.ResponseWriter, r *http.Request, rt route) {
	switch {
	case rt.ID == "" && rt.Sub == "":
		h.serveTopicCollection(w, r)
	case rt.Sub == "":
		h.serveTopic(w, r, rt.ID)
	case rt.Sub == subMessages && rt.Action == "":
		h.publishMessage(w, r, rt.ID)
	case rt.Sub == subActions && rt.Action == actionChangeCompartment:
		h.changeTopicCompartment(w, r, rt.ID)
	default:
		notFound(w, r)
	}
}

func (h *Handler) serveTopicCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createTopic(w, r)
	case http.MethodGet:
		h.listTopics(w, r)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) serveTopic(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet:
		h.getTopic(w, r, id)
	case http.MethodPut:
		h.updateTopic(w, r, id)
	case http.MethodDelete:
		h.deleteTopic(w, r, id)
	default:
		methodNotAllowed(w, r)
	}
}

func (h *Handler) createTopic(w http.ResponseWriter, r *http.Request) {
	var req createTopicRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	info, err := h.extras.CreateOCITopic(r.Context(), notifdriver.TopicConfig{
		Name:        req.Name,
		DisplayName: req.Description,
		Tags:        req.FreeformTags,
		DefinedTags: req.DefinedTags,
		Scope:       scope.Scope{Compartment: req.CompartmentID},
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	h.writeTopic(w, r, http.StatusCreated, info)
}

func (h *Handler) getTopic(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.notif.GetTopic(r.Context(), id)
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	h.writeTopic(w, r, http.StatusOK, info)
}

// writeTopic renders a single topic with the etag header the SDK reads.
func (h *Handler) writeTopic(w http.ResponseWriter, r *http.Request, status int, info *notifdriver.TopicInfo) {
	out := h.topicWire(r, info)
	setEtag(w, out.Etag)
	ocirest.WriteJSON(w, r, status, out)
}

// listTopics returns the topics in a compartment. ONS requires compartmentId
// and offers id, name and lifecycleState narrowing on top of it.
func (h *Handler) listTopics(w http.ResponseWriter, r *http.Request) {
	compartmentID, given := ocirest.RequireCompartmentID(w, r)
	if !given {
		return
	}

	query := r.URL.Query()

	infos, err := h.extras.FindOCITopics(r.Context(), notifdriver.OCITopicFilter{
		CompartmentID:  compartmentID,
		ID:             query.Get("id"),
		Name:           query.Get("name"),
		LifecycleState: query.Get("lifecycleState"),
		SortBy:         query.Get("sortBy"),
		SortOrder:      query.Get("sortOrder"),
	})
	if err != nil {
		ocirest.WriteDriverError(w, r, err)
		return
	}

	out := make([]topicResponse, 0, len(infos))
	for i := range infos {
		out = append(out, h.topicWire(r, &infos[i]))
	}

	page, ok := paginate(w, r, out)
	if !ok {
		return
	}

	ocirest.WriteJSON(w, r, http.StatusOK, page)
}

// updateTopic replaces a topic's description and tags. ONS does not rename a
// topic, so the stored name is carried through.
func (h *Handler) updateTopic(w http.ResponseWriter, r *http.Request, id string) {
	var req updateTopicRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	info, err := h.extras.UpdateTopicAttributes(r.Context(), id, req.Description, req.FreeformTags, req.DefinedTags, ifMatch(r))
	if err != nil {
		writeError(w, r, err)
		return
	}

	h.writeTopic(w, r, http.StatusOK, info)
}

// deleteTopic removes a topic and its subscriptions, answering 204. Real ONS
// returns only an opc-request-id; CloudEmu also records a work request.
func (h *Handler) deleteTopic(w http.ResponseWriter, r *http.Request, id string) {
	if _, err := h.extras.DeleteTopicIfMatch(r.Context(), id, ifMatch(r)); err != nil {
		writeError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusNoContent, nil)
}

// changeTopicCompartment moves a topic. Real ONS returns only an
// opc-request-id; CloudEmu also records a work request and answers 202.
func (h *Handler) changeTopicCompartment(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	var req changeCompartmentRequest

	if !ocirest.DecodeJSON(w, r, &req) {
		return
	}

	if _, err := h.extras.ChangeOCITopicCompartment(r.Context(), id, req.CompartmentID, ifMatch(r)); err != nil {
		writeError(w, r, err)
		return
	}

	ocirest.AcceptWorkRequest(w, r)
	ocirest.WriteJSON(w, r, http.StatusAccepted, nil)
}

// topicWire renders a topic, folding in the OCI-only state the portable
// projection has no room for.
func (h *Handler) topicWire(r *http.Request, info *notifdriver.TopicInfo) topicResponse {
	out := topicResponse{
		TopicID:        info.ID,
		Name:           info.Name,
		CompartmentID:  info.Scope.Compartment,
		APIEndpoint:    apiEndpoint(r),
		LifecycleState: notifdriver.OCIStateActive,
		Description:    info.DisplayName,
		FreeformTags:   info.Tags,
	}

	if out.FreeformTags == nil {
		out.FreeformTags = map[string]string{}
	}

	if details, ok := h.extras.TopicDetails(info.ID); ok {
		out.LifecycleState = details.LifecycleState
		out.TimeCreated = details.TimeCreated
		out.Etag = details.Etag
		out.ShortTopicID = details.ShortTopicID
		out.DefinedTags = details.DefinedTags
	}

	if out.DefinedTags == nil {
		out.DefinedTags = definedTags{}
	}

	return out
}

// paginate applies OCI's limit and page cursor to a listing.
func paginate[T any](w http.ResponseWriter, r *http.Request, items []T) ([]T, bool) {
	return ocirest.Paginate(w, r, items, "is not a page token this listing issued")
}
