package cloudtrail

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

const (
	// maxRecordedEvents bounds the in-memory management-event log. Real CloudTrail
	// keeps 90 days of LookupEvents history; the emulator keeps the most recent
	// maxRecordedEvents and drops the oldest, so a long-lived process is bounded.
	maxRecordedEvents = 2000
	// defaultLookupResults / maxLookupResults mirror the LookupEvents API, whose
	// MaxResults defaults to and is capped at 50.
	defaultLookupResults = 50
	maxLookupResults     = 50
)

// LookupAttribute keys accepted by LookupEvents, matching the AWS API.
const (
	attrEventID      = "EventId"
	attrEventName    = "EventName"
	attrEventSource  = "EventSource"
	attrUsername     = "Username"
	attrReadOnly     = "ReadOnly"
	attrAccessKeyID  = "AccessKeyId"
	attrResourceType = "ResourceType"
	attrResourceName = "ResourceName"
)

// RecordEvent appends a management event to the bounded event log LookupEvents
// reads. It is called by the wire server as API activity flows through it, so
// the emulator's audit trail reflects real API calls rather than staying empty.
// It is part of the AWS-only EventRecorder capability (see the driver package).
//
//cloudemu:nointercept the sink the server reports every request to; no AWS operation
func (m *Mock) RecordEvent(e *driver.Event) {
	now := m.now()

	// The recorder owns the timestamp, id, and the CloudTrailEvent JSON blob so
	// the clock (FakeClock in tests) and region stay in the provider.
	e.EventTime = now
	if e.EventID == "" {
		e.EventID = idgen.GenerateID("")
	}

	if e.Username == "" {
		e.Username = callerName(e.CallerARN)
	}

	if e.CloudTrailEvent == "" {
		e.CloudTrailEvent = m.cloudTrailEventJSON(e, now)
	}

	m.eventsMu.Lock()
	defer m.eventsMu.Unlock()

	m.events = append(m.events, *e)
	// Amortized trim: only re-slice once the log reaches the high-water mark
	// (2x cap), then drop back to cap. This keeps the common append O(1) instead
	// of copying the whole slice under the lock on every request past the cap.
	if len(m.events) > 2*maxRecordedEvents {
		m.events = append([]driver.Event(nil), m.events[len(m.events)-maxRecordedEvents:]...)
	}
}

// cloudTrailEventJSON renders the JSON document real CloudTrail returns in the
// CloudTrailEvent field of a LookupEvents result, the full event record.
func (m *Mock) cloudTrailEventJSON(e *driver.Event, now time.Time) string {
	doc := map[string]any{
		"eventVersion":       "1.08",
		"eventID":            e.EventID,
		"eventTime":          now.Format(time.RFC3339),
		"eventName":          e.EventName,
		"eventSource":        e.EventSource,
		"awsRegion":          m.opts.Region,
		"readOnly":           e.ReadOnly == "true",
		"managementEvent":    true,
		"eventCategory":      "Management",
		"recipientAccountId": m.opts.AccountID,
		"userIdentity":       m.userIdentity(e),
	}

	if e.ErrorCode != "" {
		doc["errorCode"], doc["errorMessage"] = e.ErrorCode, e.ErrorMessage
	}

	b, err := json.Marshal(doc)
	if err != nil {
		return ""
	}

	return string(b)
}

// LookupEvents returns management events matching the request's attribute and
// time filters, newest first, paginated. Real CloudTrail LookupEvents queries
// the last 90 days of management events; here it queries the recorded log.
//
//nolint:gocritic // in matches the driver LookupEvents signature (taken by value)
func (m *Mock) LookupEvents(_ context.Context, in driver.LookupInput) ([]driver.Event, string, error) {
	m.eventsMu.RLock()
	all := append([]driver.Event(nil), m.events...)
	m.eventsMu.RUnlock()

	// Newest first, with the event id as a stable tiebreak so a total order holds
	// even when events share a timestamp (e.g. under a FakeClock).
	sort.Slice(all, func(i, j int) bool {
		if !all[i].EventTime.Equal(all[j].EventTime) {
			return all[i].EventTime.After(all[j].EventTime)
		}

		return all[i].EventID > all[j].EventID
	})

	matched := make([]driver.Event, 0, len(all))

	for i := range all {
		if eventMatches(&all[i], &in) {
			matched = append(matched, all[i])
		}
	}

	start, end := lookupWindow(matched, in.NextToken, in.MaxResults)

	next := ""
	if end < len(matched) {
		next = matched[end-1].EventID
	}

	return matched[start:end], next, nil
}

// lookupWindow resolves the [start,end) page for a cursor token. It resumes
// strictly after the cursor event (keyed by id), not a positional offset, so
// front-insertions between pages (including a LookupEvents call recording
// itself) don't shift the boundary. A paginate-through-all scan never
// duplicates or skips events.
func lookupWindow(matched []driver.Event, token string, maxResults int32) (start, end int) {
	if token != "" {
		for i := range matched {
			if matched[i].EventID == token {
				start = i + 1
				break
			}
		}
	}

	limit := int(maxResults)
	if limit <= 0 || limit > maxLookupResults {
		limit = defaultLookupResults
	}

	end = start + limit
	if end > len(matched) {
		end = len(matched)
	}

	return start, end
}

// eventMatches reports whether an event satisfies the lookup's time window and
// every supplied attribute filter (AWS matches on the attributes given).
func eventMatches(e *driver.Event, in *driver.LookupInput) bool {
	if !in.StartTime.IsZero() && e.EventTime.Before(in.StartTime) {
		return false
	}

	if !in.EndTime.IsZero() && e.EventTime.After(in.EndTime) {
		return false
	}

	for _, a := range in.LookupAttributes {
		if !attributeMatches(e, a.AttributeKey, a.AttributeValue) {
			return false
		}
	}

	return true
}

func attributeMatches(e *driver.Event, key, value string) bool {
	switch key {
	case attrEventID:
		return e.EventID == value
	case attrEventName:
		return e.EventName == value
	case attrEventSource:
		return e.EventSource == value
	case attrUsername:
		return e.Username == value
	case attrAccessKeyID:
		return e.AccessKeyID == value
	case attrReadOnly:
		return strings.EqualFold(e.ReadOnly, value)
	case attrResourceType, attrResourceName:
		// Resources are not modeled on recorded events; nothing matches, matching
		// real CloudTrail returning no events for an unmatched resource filter.
		return false
	default:
		return false
	}
}

// The kinds of caller in the resource of an ARN.
const (
	callerSession   = "assumed-role"
	callerFederated = "federated-user"
	callerRoot      = "root"
)

// identityElement is a userIdentity or sessionIssuer element.
type identityElement struct {
	Type        string `json:"type"`
	PrincipalID string `json:"principalId,omitempty"`
	ARN         string `json:"arn,omitempty"`
	AccountID   string `json:"accountId"`
	AccessKeyID string `json:"accessKeyId,omitempty"`
	UserName    string `json:"userName,omitempty"`
	// SessionContext holds the sessionIssuer: the role of a role session.
	SessionContext map[string]identityElement `json:"sessionContext,omitempty"`
}

// callerParts splits the resource of a caller ARN: the kind ("user",
// "assumed-role", "federated-user" or "root"), the name, and the role of an
// assumed-role session. The path of a user is left out.
func callerParts(arn string) (kind, name, role string) {
	resource := arn[strings.LastIndex(arn, ":")+1:]

	kind, rest, _ := strings.Cut(resource, "/")
	name = rest[strings.LastIndex(rest, "/")+1:]

	if kind == callerSession {
		role, name, _ = strings.Cut(rest, "/")
	}

	return kind, name, role
}

// callerName is the Username of an event: the name of the user, or of the
// session of a role.
func callerName(arn string) string {
	kind, name, _ := callerParts(arn)
	if kind == callerRoot {
		return kind
	}

	return name
}

// userIdentity is the userIdentity element of an event record, in the shape
// CloudTrail has for the kind of caller.
func (m *Mock) userIdentity(e *driver.Event) identityElement {
	id := identityElement{
		Type: "IAMUser", PrincipalID: e.CallerID, ARN: e.CallerARN, AccountID: m.opts.AccountID, AccessKeyID: e.AccessKeyID,
	}

	switch kind, _, role := callerParts(e.CallerARN); kind {
	case callerSession:
		roleID, _, _ := strings.Cut(e.CallerID, ":")
		id.Type = "AssumedRole"
		id.SessionContext = map[string]identityElement{"sessionIssuer": {
			Type: "Role", PrincipalID: roleID, ARN: idgen.AWSARN("iam", "", m.opts.AccountID, "role/"+role),
			AccountID: m.opts.AccountID, UserName: role,
		}}
	case callerFederated:
		id.Type = "FederatedUser"
	case callerRoot:
		id.Type = "Root"
	default:
		id.UserName = e.Username
	}

	return id
}
