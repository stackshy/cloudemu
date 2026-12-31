package redshift

import (
	"encoding/xml"
	"fmt"
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	// apiVersion is the Redshift query API version.
	apiVersion = "2012-12-01"
	// scopeRedshift is the SigV4 credential-scope service name for Redshift.
	scopeRedshift = "redshift"
	// actionDescribeEvents is shared with RDS and ElastiCache.
	actionDescribeEvents = "DescribeEvents"
	// eventKeyLayout has a fixed width, so its texts sort by time.
	eventKeyLayout = "2006-01-02T15:04:05.000000000Z"
)

type eventXML struct {
	SourceIdentifier string   `xml:"SourceIdentifier,omitempty"`
	SourceType       string   `xml:"SourceType,omitempty"`
	Message          string   `xml:"Message,omitempty"`
	EventCategories  []string `xml:"EventCategories>EventCategory,omitempty"`
	Severity         string   `xml:"Severity,omitempty"`
	Date             string   `xml:"Date,omitempty"`
	EventID          string   `xml:"EventId,omitempty"`
}

type describeEventsResponse struct {
	XMLName  xml.Name         `xml:"DescribeEventsResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   eventsResult     `xml:"DescribeEventsResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type eventsResult struct {
	Events []eventXML `xml:"Events>Event"`
	Marker string     `xml:"Marker,omitempty"`
}

func (h *Handler) describeEvents(w http.ResponseWriter, r *http.Request) {
	lister, ok := h.db.(rdbdriver.RedshiftEvents)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	form := r.Form

	start, end, err := parseTimeRange(form)
	if err != nil {
		writeErr(w, err)
		return
	}

	events, err := lister.DescribeEvents(r.Context(), &rdbdriver.RedshiftEventsInput{
		SourceIdentifier: form.Get("SourceIdentifier"),
		SourceType:       form.Get("SourceType"),
		StartTime:        start,
		EndTime:          end,
		Duration:         formInt(form.Get("Duration")),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	// By time, then by the order the events were recorded in.
	key := func(e rdbdriver.RedshiftEvent) []string {
		return []string{e.Date.UTC().Format(eventKeyLayout), fmt.Sprintf("%020d", e.Seq)}
	}

	page, err := pagination.KeyedPage(events, key, pagination.Ascending,
		form.Get("Marker"), clampMaxRecords(formInt(form.Get("MaxRecords"))))
	if err != nil {
		writeInvalidMarker(w)
		return
	}

	out := make([]eventXML, 0, len(page.Items))

	for i := range page.Items {
		e := &page.Items[i]
		out = append(out, eventXML{
			SourceIdentifier: e.SourceIdentifier,
			SourceType:       e.SourceType,
			Message:          e.Message,
			EventCategories:  e.EventCategories,
			Severity:         e.Severity,
			Date:             e.Date.UTC().Format(timeLayout),
			EventID:          e.EventID,
		})
	}

	awsquery.WriteXMLResponse(w, describeEventsResponse{
		Xmlns:    Namespace,
		Result:   eventsResult{Events: out, Marker: page.NextPageToken},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
