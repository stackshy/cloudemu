package elasticache

import (
	"encoding/xml"
	"net/http"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	// apiVersion is the ElastiCache query API version.
	apiVersion = "2015-02-02"
	// actionDescribeEvents is shared with RDS and Redshift.
	actionDescribeEvents = "DescribeEvents"
)

// Limits on DescribeEvents inputs, from the ElastiCache API reference.
const (
	minEventRecords  = 20
	maxEventRecords  = 100
	maxEventDuration = 20160 // minutes, 14 days
)

// eventSourceTypes are the SourceType values ElastiCache accepts.
var eventSourceTypes = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"cache-cluster":             {},
	"cache-parameter-group":     {},
	"cache-security-group":      {},
	"cache-subnet-group":        {},
	"replication-group":         {},
	"serverless-cache":          {},
	"serverless-cache-snapshot": {},
	"user":                      {},
	"user-group":                {},
}

type eventXML struct {
	SourceIdentifier string `xml:"SourceIdentifier,omitempty"`
	SourceType       string `xml:"SourceType,omitempty"`
	Message          string `xml:"Message,omitempty"`
	Date             string `xml:"Date,omitempty"`
}

type describeEventsResponse struct {
	XMLName  xml.Name         `xml:"DescribeEventsResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   eventsResult     `xml:"DescribeEventsResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type eventsResult struct {
	Marker string     `xml:"Marker,omitempty"`
	Events []eventXML `xml:"Events>Event"`
}

// eventTimeLayouts are the ISO 8601 forms accepted for StartTime/EndTime.
//
//nolint:gochecknoglobals // static lookup table
var eventTimeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04Z", "2006-01-02T15:04:05Z", time.DateOnly}

// describeEvents checks the inputs and returns the matching events from the
// provider's event timeline. A cache backend without the Events capability
// has no timeline and answers an empty list.
func (h *Handler) describeEvents(w http.ResponseWriter, r *http.Request) {
	if msg := validateDescribeEvents(r); msg != "" {
		awsquery.WriteXMLError(w, http.StatusBadRequest, "InvalidParameterValue", msg)
		return
	}

	out := eventsResult{Events: []eventXML{}}

	if store, ok := h.cache.(cachedriver.Events); ok {
		in, err := parseDescribeEventsInput(r)
		if err != nil {
			writeErr(w, err)
			return
		}

		events, marker, err := store.DescribeEvents(r.Context(), in)
		if err != nil {
			writeErr(w, err)
			return
		}

		out.Marker = marker

		for i := range events {
			out.Events = append(out.Events, eventXML{
				SourceIdentifier: events[i].SourceIdentifier,
				SourceType:       events[i].SourceType,
				Message:          events[i].Message,
				Date:             events[i].Date.UTC().Format("2006-01-02T15:04:05.000Z"),
			})
		}
	}

	awsquery.WriteXMLResponse(w, describeEventsResponse{
		Xmlns:    Namespace,
		Result:   out,
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// parseDescribeEventsInput reads the DescribeEvents filters. The numeric
// ranges were checked by validateDescribeEvents; a malformed timestamp is an
// InvalidParameterValue.
func parseDescribeEventsInput(r *http.Request) (cachedriver.DescribeEventsInput, error) {
	in := cachedriver.DescribeEventsInput{
		SourceType:       r.Form.Get("SourceType"),
		SourceIdentifier: r.Form.Get("SourceIdentifier"),
		Marker:           r.Form.Get("Marker"),
	}

	in.Duration, _ = strconv.Atoi(r.Form.Get("Duration"))
	in.MaxRecords, _ = strconv.Atoi(r.Form.Get("MaxRecords"))

	var err error

	if in.StartTime, err = parseEventTime(r, "StartTime"); err != nil {
		return in, err
	}

	in.EndTime, err = parseEventTime(r, "EndTime")

	return in, err
}

func parseEventTime(r *http.Request, key string) (time.Time, error) {
	v := r.Form.Get(key)
	if v == "" {
		return time.Time{}, nil
	}

	for _, layout := range eventTimeLayouts {
		if t, err := time.Parse(layout, v); err == nil {
			return t.UTC(), nil
		}
	}

	return time.Time{}, cerrors.Newf(cerrors.InvalidArgument, "Invalid value for %s: %s", key, v)
}

// validateDescribeEvents returns an error message, or "" when the input is valid.
func validateDescribeEvents(r *http.Request) string {
	if st := r.Form.Get("SourceType"); st != "" {
		if _, ok := eventSourceTypes[st]; !ok {
			return "Invalid value for SourceType: " + st
		}
	}

	if !intInRange(r.Form.Get("MaxRecords"), minEventRecords, maxEventRecords) {
		return "MaxRecords must be between 20 and 100"
	}

	if !intInRange(r.Form.Get("Duration"), 0, maxEventDuration) {
		return "Duration must be between 0 and 20160 minutes"
	}

	return ""
}

// intInRange reports whether raw is empty or an integer in [lo, hi].
func intInRange(raw string, lo, hi int) bool {
	if raw == "" {
		return true
	}

	n, err := strconv.Atoi(raw)

	return err == nil && n >= lo && n <= hi
}
