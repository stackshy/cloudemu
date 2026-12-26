package elasticache

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	ecprovider "github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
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

// describeEvents checks the inputs and returns the events the driver recorded.
func (h *Handler) describeEvents(w http.ResponseWriter, r *http.Request) {
	if msg := validateDescribeEvents(r); msg != "" {
		awsquery.WriteQueryError(w, Namespace, http.StatusBadRequest, "InvalidParameterValue", msg)
		return
	}

	filter, err := parseEventFilter(r.Form)
	if err != nil {
		writeErr(w, err)
		return
	}

	var events []cachedriver.Event

	if log, ok := h.cache.(cachedriver.EventLog); ok {
		if events, err = log.DescribeEvents(r.Context(), &filter); err != nil {
			writeErr(w, err)
			return
		}
	}

	events, marker, err := pageOf(r.Form, events)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]eventXML, 0, len(events))
	for _, e := range events {
		out = append(out, eventXML{
			SourceIdentifier: e.SourceID, SourceType: e.SourceType, Message: e.Message,
			Date: e.Date.UTC().Format(time.RFC3339),
		})
	}

	awsquery.WriteXMLResponse(w, describeEventsResponse{
		Xmlns:    Namespace,
		Result:   eventsResult{Marker: marker, Events: out},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

// parseEventFilter reads the DescribeEvents filters. Duration is a look-back in
// minutes and cannot be combined with StartTime/EndTime.
func parseEventFilter(form url.Values) (cachedriver.EventFilter, error) {
	// SourceIdentifier alone is accepted: the ElastiCache reference, unlike the
	// RDS one, does not require SourceType with it.
	f := cachedriver.EventFilter{SourceID: form.Get("SourceIdentifier"), SourceType: form.Get("SourceType")}

	if d := form.Get("Duration"); d != "" {
		if form.Has("StartTime") || form.Has("EndTime") {
			return f, ecprovider.NewFault(cerrors.InvalidArgument, ecprovider.FaultInvalidParameterCombination,
				"Duration cannot be combined with StartTime or EndTime")
		}

		mins, _ := strconv.Atoi(d)
		f.Window = time.Duration(mins) * time.Minute
	}

	var err error
	if f.Start, err = parseTimeParam(form, "StartTime"); err != nil {
		return f, err
	}

	if f.End, err = parseTimeParam(form, "EndTime"); err != nil {
		return f, err
	}

	if !f.Start.IsZero() && !f.End.IsZero() && f.Start.After(f.End) {
		return f, paramValueError("StartTime must be before EndTime")
	}

	return f, nil
}

func parseTimeParam(form url.Values, key string) (time.Time, error) {
	raw := form.Get(key)
	if raw == "" {
		return time.Time{}, nil
	}

	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, paramValueError("Invalid %s: %s", key, raw)
	}

	return t, nil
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
