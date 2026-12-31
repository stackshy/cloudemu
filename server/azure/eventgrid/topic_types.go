package eventgrid

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	topicTypesPath        = "/providers/Microsoft.EventGrid/topicTypes"
	topicTypeResourceType = "Microsoft.EventGrid/topicTypes"
	eventTypeResourceType = "Microsoft.EventGrid/topicTypes/eventTypes"
	segEventTypes         = "eventTypes"
)

type topicTypeJSON struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"type"`
	Properties topicTypeProperties `json:"properties"`
}

type topicTypeProperties struct {
	Provider                 string   `json:"provider"`
	DisplayName              string   `json:"displayName"`
	Description              string   `json:"description"`
	ResourceRegionType       string   `json:"resourceRegionType"`
	ProvisioningState        string   `json:"provisioningState"`
	SourceResourceFormat     string   `json:"sourceResourceFormat"`
	SupportedScopesForSource []string `json:"supportedScopesForSource"`
}

type eventTypeJSON struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"type"`
	Properties eventTypeProperties `json:"properties"`
}

type eventTypeProperties struct {
	DisplayName    string `json:"displayName"`
	Description    string `json:"description"`
	SchemaURL      string `json:"schemaUrl"`
	IsInDefaultSet bool   `json:"isInDefaultSet"`
}

func toTopicTypeJSON(t *ebdriver.EventGridTopicType) topicTypeJSON {
	return topicTypeJSON{
		ID:   strings.TrimPrefix(topicTypesPath, "/") + "/" + t.Name,
		Name: t.Name,
		Type: topicTypeResourceType,
		Properties: topicTypeProperties{
			Provider: t.Provider, DisplayName: t.DisplayName, Description: t.Description,
			ResourceRegionType: t.RegionType, ProvisioningState: systemTopicProvisioningState,
			SourceResourceFormat: t.SourceFormat, SupportedScopesForSource: []string{t.Scope},
		},
	}
}

// isTopicTypesPath reports whether path addresses the tenant-level topic type
// catalog: /providers/Microsoft.EventGrid/topicTypes[/{t}[/eventTypes]].
func isTopicTypesPath(path string) bool {
	p := strings.TrimRight(path, "/")

	return strings.EqualFold(p, topicTypesPath) ||
		len(p) > len(topicTypesPath) && strings.EqualFold(p[:len(topicTypesPath)+1], topicTypesPath+"/")
}

// serveTopicTypes serves TopicTypes List, Get and ListEventTypes.
func (h *Handler) serveTopicTypes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	rest := strings.Trim(strings.TrimRight(r.URL.Path, "/")[len(topicTypesPath):], "/")
	if rest == "" {
		h.listTopicTypes(w, r)
		return
	}

	name, child, hasChild := strings.Cut(rest, "/")

	t, err := h.grid.GetTopicType(r.Context(), name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	switch {
	case !hasChild:
		azurearm.WriteJSON(w, http.StatusOK, toTopicTypeJSON(t))
	case strings.EqualFold(child, segEventTypes):
		writeList(w, toEventTypesJSON(t))
	default:
		azurearm.WriteCErr(w, cerrors.New(cerrors.NotFound, "The topic type '"+name+"' was not found."))
	}
}

func (h *Handler) listTopicTypes(w http.ResponseWriter, r *http.Request) {
	types, err := h.grid.ListTopicTypes(r.Context())
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := make([]topicTypeJSON, 0, len(types))
	for i := range types {
		out = append(out, toTopicTypeJSON(&types[i]))
	}

	writeList(w, out)
}

func toEventTypesJSON(t *ebdriver.EventGridTopicType) []eventTypeJSON {
	out := make([]eventTypeJSON, 0, len(t.EventTypes))
	for _, et := range t.EventTypes {
		out = append(out, eventTypeJSON{
			ID:   strings.TrimPrefix(topicTypesPath, "/") + "/" + t.Name + "/" + segEventTypes + "/" + et,
			Name: et,
			Type: eventTypeResourceType,
			Properties: eventTypeProperties{
				DisplayName: displayNameOf(et), Description: displayNameOf(et) + " event.",
				SchemaURL: "tbd", IsInDefaultSet: true,
			},
		})
	}

	return out
}

// displayNameOf turns Microsoft.Storage.BlobCreated into "Blob Created".
func displayNameOf(eventType string) string {
	short := eventType[strings.LastIndex(eventType, ".")+1:]

	var b strings.Builder

	for i, c := range short {
		if i > 0 && c >= 'A' && c <= 'Z' {
			b.WriteByte(' ')
		}

		b.WriteRune(c)
	}

	return b.String()
}
