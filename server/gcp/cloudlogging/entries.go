package cloudlogging

import (
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// maxWriteBody is one byte over the entries:write request limit, so the
// backend can tell an oversized request apart.
const maxWriteBody = 10<<20 + 1

// JSON keys of the google.rpc error payloads.
const (
	typeKey    = "@type"
	codeKey    = "code"
	messageKey = "message"
)

// logEntryJSON is the Cloud Logging LogEntry resource.
type logEntryJSON struct {
	LogName          string             `json:"logName,omitempty"`
	Resource         *monitoredResource `json:"resource,omitempty"`
	Timestamp        string             `json:"timestamp,omitempty"`
	ReceiveTimestamp string             `json:"receiveTimestamp,omitempty"`
	Severity         severity           `json:"severity,omitempty"`
	InsertID         string             `json:"insertId,omitempty"`
	Labels           map[string]string  `json:"labels,omitempty"`
	TextPayload      *string            `json:"textPayload,omitempty"`
	JSONPayload      map[string]any     `json:"jsonPayload,omitempty"`
	ProtoPayload     map[string]any     `json:"protoPayload,omitempty"`
	HTTPRequest      map[string]any     `json:"httpRequest,omitempty"`
	Operation        map[string]any     `json:"operation,omitempty"`
	SourceLocation   map[string]any     `json:"sourceLocation,omitempty"`
	Split            map[string]any     `json:"split,omitempty"`
	Trace            string             `json:"trace,omitempty"`
	SpanID           string             `json:"spanId,omitempty"`
	TraceSampled     bool               `json:"traceSampled,omitempty"`
}

type monitoredResource struct {
	Type   string            `json:"type,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

// severity accepts the enum name or its number.
type severity string

func (s *severity) UnmarshalJSON(b []byte) error {
	var n int
	if json.Unmarshal(b, &n) == nil {
		*s = severity(strconv.Itoa(n))
		return nil
	}

	return json.Unmarshal(b, (*string)(s))
}

type writeRequestJSON struct {
	LogName        string             `json:"logName"`
	Resource       *monitoredResource `json:"resource"`
	Labels         map[string]string  `json:"labels"`
	Entries        []logEntryJSON     `json:"entries"`
	PartialSuccess bool               `json:"partialSuccess"`
	DryRun         bool               `json:"dryRun"`
}

type listRequestJSON struct {
	ProjectIDs    []string `json:"projectIds"`
	ResourceNames []string `json:"resourceNames"`
	Filter        string   `json:"filter"`
	OrderBy       string   `json:"orderBy"`
	PageSize      int      `json:"pageSize"`
	PageToken     string   `json:"pageToken"`
}

type listEntriesJSON struct {
	Entries       []logEntryJSON `json:"entries,omitempty"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
}

func toDriverResource(r *monitoredResource) *logdriver.MonitoredResource {
	if r == nil {
		return nil
	}

	return &logdriver.MonitoredResource{Type: r.Type, Labels: r.Labels}
}

func (e *logEntryJSON) toDriver() (logdriver.GCPLogEntry, error) {
	out := logdriver.GCPLogEntry{
		LogName: e.LogName, Resource: toDriverResource(e.Resource), Severity: string(e.Severity),
		InsertID: e.InsertID, Labels: e.Labels, JSONPayload: e.JSONPayload,
		ProtoPayload: e.ProtoPayload, HTTPRequest: e.HTTPRequest, Operation: e.Operation,
		SourceLocation: e.SourceLocation, Split: e.Split, Trace: e.Trace, SpanID: e.SpanID, TraceSampled: e.TraceSampled,
	}

	if e.TextPayload != nil {
		out.TextPayload, out.TextPayloadSet = *e.TextPayload, true
	}

	if e.Timestamp == "" {
		return out, nil
	}

	t, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		return out, cerrors.Newf(cerrors.InvalidArgument, "Invalid value for timestamp: %q", e.Timestamp)
	}

	out.Timestamp = t

	return out, nil
}

func toEntryJSON(e *logdriver.GCPLogEntry) logEntryJSON {
	out := logEntryJSON{
		LogName: e.LogName, Timestamp: formatTime(e.Timestamp), ReceiveTimestamp: formatTime(e.ReceiveTimestamp),
		Severity: severity(e.Severity), InsertID: e.InsertID, Labels: e.Labels,
		JSONPayload: e.JSONPayload, ProtoPayload: e.ProtoPayload, HTTPRequest: e.HTTPRequest,
		Operation: e.Operation, SourceLocation: e.SourceLocation, Split: e.Split,
		Trace: e.Trace, SpanID: e.SpanID, TraceSampled: e.TraceSampled,
	}
	if e.TextPayloadSet || e.TextPayload != "" {
		out.TextPayload = &e.TextPayload
	}

	if e.Resource != nil {
		out.Resource = &monitoredResource{Type: e.Resource.Type, Labels: e.Resource.Labels}
	}

	return out
}

func decodeWrite(w http.ResponseWriter, r *http.Request) (*logdriver.WriteEntriesRequest, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWriteBody))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return nil, false
	}

	out := &logdriver.WriteEntriesRequest{SizeBytes: len(body)}
	if len(body) >= maxWriteBody {
		return out, true
	}

	var req writeRequestJSON
	if err := json.Unmarshal(body, &req); err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "Invalid JSON payload received. "+err.Error()))
		return nil, false
	}

	out.LogName, out.Resource, out.Labels = req.LogName, toDriverResource(req.Resource), req.Labels
	out.PartialSuccess, out.DryRun = req.PartialSuccess, req.DryRun

	for i := range req.Entries {
		e, err := req.Entries[i].toDriver()
		if err != nil {
			writeErr(w, err)
			return nil, false
		}

		out.Entries = append(out.Entries, e)
	}

	return out, true
}

func writeEntries(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging) {
	req, ok := decodeWrite(w, r)
	if !ok {
		return
	}

	err := gcp.WriteEntries(r.Context(), req)

	if failed, ok := cerrors.DetailOf[logdriver.EntryFailures](err); ok {
		writePartialError(w, err, failed)
		return
	}

	respondEmpty(w, err)
}

// writePartialError reports the rejected entries of a partialSuccess write in
// the WriteLogEntriesPartialErrors detail.
func writePartialError(w http.ResponseWriter, err error, failed logdriver.EntryFailures) {
	indexes := make([]int, 0, len(failed.Entries))
	for i := range failed.Entries {
		indexes = append(indexes, i)
	}

	sort.Ints(indexes)

	details := map[string]any{}
	for _, i := range indexes {
		_, rpc := entryStatus(failed.Entries[i])
		details[strconv.Itoa(i)] = map[string]any{codeKey: rpc, messageKey: cerrors.Message(failed.Entries[i])}
	}

	code, _ := entryStatus(err)
	e := gcprest.Errors().Codes[code]
	gcprest.WriteJSON(w, e.HTTP, map[string]any{"error": map[string]any{
		codeKey:    e.HTTP,
		messageKey: cerrors.Message(err),
		"status":   e.Status,
		"details": []any{map[string]any{
			typeKey:          "type.googleapis.com/google.logging.v2.WriteLogEntriesPartialErrors",
			"logEntryErrors": details,
		}},
	}})
}

// entryStatus is the code of a rejected entry and its number in google.rpc.Code.
// An entry is refused for its project or for its content.
func entryStatus(err error) (code cerrors.Code, rpcCode int) {
	const rpcInvalidArgument, rpcPermissionDenied = 3, 7

	if cerrors.IsPermissionDenied(err) {
		return cerrors.PermissionDenied, rpcPermissionDenied
	}

	return cerrors.InvalidArgument, rpcInvalidArgument
}

func listEntries(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging) {
	var req listRequestJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	// The deprecated projectIds are added to resourceNames.
	for _, p := range req.ProjectIDs {
		req.ResourceNames = append(req.ResourceNames, projectsSeg+"/"+strings.TrimPrefix(p, projectsSeg+"/"))
	}

	entries, next, err := gcp.ListEntries(r.Context(), &logdriver.ListEntriesRequest{
		ResourceNames: req.ResourceNames, Filter: req.Filter, OrderBy: req.OrderBy,
		PageSize: req.PageSize, PageToken: req.PageToken,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	out := listEntriesJSON{NextPageToken: next}
	for i := range entries {
		out.Entries = append(out.Entries, toEntryJSON(&entries[i]))
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

func serveLogs(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	if rt.id == "" {
		if allow(w, r, http.MethodGet) {
			names, err := gcp.ListLogNames(r.Context(), rt.parent)
			respondList(w, r, "logNames", names, err, func(s *string) string { return *s })
		}

		return
	}

	// net/http has already percent-decoded the log id.
	if allow(w, r, http.MethodDelete) {
		respondEmpty(w, gcp.DeleteLog(r.Context(), rt.parent, rt.id))
	}
}
