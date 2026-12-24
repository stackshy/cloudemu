package redshift

import (
	"context"
	"encoding/xml"
	"net/http"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
	redshiftprovider "github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const (
	// apiVersion is the Redshift query API version.
	apiVersion = "2012-12-01"
	// scopeRedshift is the SigV4 credential-scope service name for Redshift.
	scopeRedshift = "redshift"
	// actionDescribeEvents is shared with RDS and ElastiCache.
	actionDescribeEvents = "DescribeEvents"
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

// eventLister is the AWS-only DescribeEvents surface.
type eventLister interface {
	DescribeEvents(ctx context.Context, in *redshiftprovider.DescribeEventsInput) ([]redshiftprovider.Event, error)
}

func (h *Handler) describeEvents(w http.ResponseWriter, r *http.Request) {
	lister, ok := h.db.(eventLister)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	form := r.Form

	start, end, err := formTimeRange(form)
	if err != nil {
		writeErr(w, err)
		return
	}

	events, err := lister.DescribeEvents(r.Context(), &redshiftprovider.DescribeEventsInput{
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

	page, err := pagination.Paginate(events, form.Get("Marker"), clampMaxRecords(formInt(form.Get("MaxRecords"))))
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

// ownsSharedRequest reports whether a shared-verb request is meant for
// Redshift. Unsigned requests with no Version still match.
func ownsSharedRequest(r *http.Request) bool {
	if svc := awsquery.CredentialScopeService(r.Header.Get("Authorization")); svc != "" && svc != scopeRedshift {
		return false
	}

	v := r.Form.Get("Version")

	return v == "" || v == apiVersion
}
