package redshift

import (
	"encoding/xml"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type eventInfoMapXML struct {
	EventID          string   `xml:"EventId"`
	EventCategories  []string `xml:"EventCategories>EventCategory"`
	EventDescription string   `xml:"EventDescription"`
	Severity         string   `xml:"Severity"`
}

type eventCategoriesMapXML struct {
	SourceType string            `xml:"SourceType"`
	Events     []eventInfoMapXML `xml:"Events>EventInfoMap"`
}

type describeEventCategoriesResponse struct {
	XMLName  xml.Name                `xml:"DescribeEventCategoriesResponse"`
	Xmlns    string                  `xml:"xmlns,attr"`
	Maps     []eventCategoriesMapXML `xml:"DescribeEventCategoriesResult>EventCategoriesMapList>EventCategoriesMap"`
	Metadata responseMetadata        `xml:"ResponseMetadata"`
}

func (h *Handler) describeEventCategories(w http.ResponseWriter, r *http.Request) {
	store, ok := h.db.(rdbdriver.RedshiftEvents)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	sources, err := store.ListEventCategories(r.Context(), r.Form.Get("SourceType"))
	if err != nil {
		writeErr(w, err)
		return
	}

	maps := make([]eventCategoriesMapXML, 0, len(sources))

	for _, src := range sources {
		events := make([]eventInfoMapXML, 0, len(src.Events))
		for _, e := range src.Events {
			events = append(events, eventInfoMapXML{
				EventID: e.EventID, EventCategories: e.EventCategories, EventDescription: e.Description, Severity: e.Severity,
			})
		}

		maps = append(maps, eventCategoriesMapXML{SourceType: src.SourceType, Events: events})
	}

	awsquery.WriteXMLResponse(w, describeEventCategoriesResponse{
		Xmlns: Namespace, Maps: maps, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
