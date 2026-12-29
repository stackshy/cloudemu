package eventbridge

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// defaultBusName is the implicit bus EventBridge routes to when a request omits
// EventBusName; it mirrors the driver's own default.
const defaultBusName = "default"

type tagJSON struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

// --- request envelopes ---

type createEventBusRequest struct {
	Name            string    `json:"Name"`
	EventSourceName string    `json:"EventSourceName"`
	Description     string    `json:"Description"`
	Tags            []tagJSON `json:"Tags"`
}

type nameRequest struct {
	Name string `json:"Name"`
}

type listEventBusesRequest struct {
	NamePrefix string `json:"NamePrefix"`
	Limit      int    `json:"Limit"`
	NextToken  string `json:"NextToken"`
}

type putRuleRequest struct {
	Name               string    `json:"Name"`
	EventBusName       string    `json:"EventBusName"`
	Description        string    `json:"Description"`
	EventPattern       string    `json:"EventPattern"`
	ScheduleExpression string    `json:"ScheduleExpression"`
	RoleArn            string    `json:"RoleArn"`
	State              string    `json:"State"`
	Tags               []tagJSON `json:"Tags"`
}

type ruleRefRequest struct {
	Name         string `json:"Name"`
	EventBusName string `json:"EventBusName"`
}

type listRulesRequest struct {
	EventBusName string `json:"EventBusName"`
	NamePrefix   string `json:"NamePrefix"`
	Limit        int    `json:"Limit"`
	NextToken    string `json:"NextToken"`
}

type targetJSON struct {
	ID               string          `json:"Id"`
	ARN              string          `json:"Arn"`
	Input            string          `json:"Input,omitempty"`
	InputPath        string          `json:"InputPath,omitempty"`
	RoleArn          string          `json:"RoleArn,omitempty"`
	InputTransformer json.RawMessage `json:"InputTransformer,omitempty"`
	DeadLetterConfig json.RawMessage `json:"DeadLetterConfig,omitempty"`
	RetryPolicy      json.RawMessage `json:"RetryPolicy,omitempty"`
	HTTPParameters   json.RawMessage `json:"HttpParameters,omitempty"`
}

type putTargetsRequest struct {
	Rule         string       `json:"Rule"`
	EventBusName string       `json:"EventBusName"`
	Targets      []targetJSON `json:"Targets"`
}

type removeTargetsRequest struct {
	Rule         string   `json:"Rule"`
	EventBusName string   `json:"EventBusName"`
	Ids          []string `json:"Ids"`
}

type listTargetsByRuleRequest struct {
	Rule         string `json:"Rule"`
	EventBusName string `json:"EventBusName"`
	Limit        int    `json:"Limit"`
	NextToken    string `json:"NextToken"`
}

type putEventsEntry struct {
	Source       string   `json:"Source"`
	DetailType   string   `json:"DetailType"`
	Detail       string   `json:"Detail"`
	EventBusName string   `json:"EventBusName"`
	Resources    []string `json:"Resources"`
	// Time is the caller-supplied event timestamp (Unix epoch seconds, the AWS
	// JSON protocol's timestamp wire form). Real EventBridge uses the time of
	// the PutEvents call when omitted, matching a nil pointer here.
	Time *float64 `json:"Time"`
}

type putEventsRequest struct {
	Entries []putEventsEntry `json:"Entries"`
	// EndpointID names the global endpoint the request was sent through.
	EndpointID string `json:"EndpointId"`
}

type testEventPatternRequest struct {
	Event        string `json:"Event"`
	EventPattern string `json:"EventPattern"`
}

// --- response envelopes ---

type createEventBusResponse struct {
	EventBusArn string `json:"EventBusArn"`
	Description string `json:"Description,omitempty"`
}

type describeEventBusResponse struct {
	Arn          string  `json:"Arn"`
	Name         string  `json:"Name"`
	Description  string  `json:"Description,omitempty"`
	CreationTime float64 `json:"CreationTime,omitempty"`
	Policy       string  `json:"Policy,omitempty"`
}

type eventBusEntry struct {
	Arn          string  `json:"Arn"`
	Name         string  `json:"Name"`
	Description  string  `json:"Description,omitempty"`
	CreationTime float64 `json:"CreationTime,omitempty"`
}

type listEventBusesResponse struct {
	EventBuses []eventBusEntry `json:"EventBuses"`
	NextToken  string          `json:"NextToken,omitempty"`
}

type putRuleResponse struct {
	RuleArn string `json:"RuleArn"`
}

type describeRuleResponse struct {
	Arn                string `json:"Arn"`
	Name               string `json:"Name"`
	EventBusName       string `json:"EventBusName"`
	Description        string `json:"Description,omitempty"`
	EventPattern       string `json:"EventPattern,omitempty"`
	ScheduleExpression string `json:"ScheduleExpression,omitempty"`
	RoleArn            string `json:"RoleArn,omitempty"`
	State              string `json:"State"`
}

type ruleEntry struct {
	Arn                string `json:"Arn"`
	Name               string `json:"Name"`
	EventBusName       string `json:"EventBusName"`
	Description        string `json:"Description,omitempty"`
	EventPattern       string `json:"EventPattern,omitempty"`
	ScheduleExpression string `json:"ScheduleExpression,omitempty"`
	RoleArn            string `json:"RoleArn,omitempty"`
	State              string `json:"State"`
}

type listRulesResponse struct {
	Rules     []ruleEntry `json:"Rules"`
	NextToken string      `json:"NextToken,omitempty"`
}

type putTargetsResponse struct {
	FailedEntryCount int   `json:"FailedEntryCount"`
	FailedEntries    []any `json:"FailedEntries"`
}

type removeTargetsResponse struct {
	FailedEntryCount int   `json:"FailedEntryCount"`
	FailedEntries    []any `json:"FailedEntries"`
}

type listTargetsByRuleResponse struct {
	Targets   []targetJSON `json:"Targets"`
	NextToken string       `json:"NextToken,omitempty"`
}

type putEventsResultEntry struct {
	EventID      string `json:"EventId,omitempty"`
	ErrorCode    string `json:"ErrorCode,omitempty"`
	ErrorMessage string `json:"ErrorMessage,omitempty"`
}

type putEventsResponse struct {
	FailedEntryCount int                    `json:"FailedEntryCount"`
	Entries          []putEventsResultEntry `json:"Entries"`
}

type testEventPatternResponse struct {
	Result bool `json:"Result"`
}

// --- helpers ---

// eventBusARNInfix is the fixed segment separating an event bus ARN's account
// ID from the bus name, e.g. "arn:aws:events:us-east-1:123456789012:event-bus/my-bus".
const eventBusARNInfix = ":event-bus/"

// busNameOrDefault resolves an optional EventBusName to the driver-facing bus
// name, mirroring the driver's default-bus behavior. Real EventBridge accepts
// either the bus name or its ARN in every EventBusName-shaped parameter (see
// e.g. the DescribeEventBus API's Name parameter: "The name or ARN of the
// event bus..."), so an ARN is resolved to the bus name it references.
func busNameOrDefault(name string) string {
	if name == "" {
		return defaultBusName
	}

	if idx := strings.LastIndex(name, eventBusARNInfix); idx != -1 {
		return name[idx+len(eventBusARNInfix):]
	}

	return name
}

func tagsToMap(tags []tagJSON) map[string]string {
	if len(tags) == 0 {
		return nil
	}

	out := make(map[string]string, len(tags))
	for _, t := range tags {
		out[t.Key] = t.Value
	}

	return out
}

// epochSeconds converts an RFC3339 timestamp to Unix epoch seconds, the form
// the AWS JSON protocol uses for timestamp fields. Returns 0 on parse failure.
func epochSeconds(iso string) float64 {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return 0
	}

	return float64(t.Unix())
}

// ruleARN synthesizes an EventBridge rule ARN. The driver's Rule carries no
// ARN, so we derive a stable identifier the SDK can round-trip. Real
// EventBridge omits the bus segment for a rule on the default bus
// ("arn:aws:events:<region>:<account>:rule/<rule>") and includes it only for
// a custom-bus rule ("arn:aws:events:<region>:<account>:rule/<bus>/<rule>").
// See the PutRule API's sample response, which has no bus segment for a
// default-bus rule.
func (h *Handler) ruleARN(bus, rule string) string {
	if bus == "" || bus == defaultBusName {
		return "arn:aws:events:" + h.region + ":" + h.accountID + ":rule/" + rule
	}

	return "arn:aws:events:" + h.region + ":" + h.accountID + ":rule/" + bus + "/" + rule
}

// paginateRules sorts rule entries by name and applies EventBridge's ListRules
// NamePrefix-independent pagination: NextToken resumes after the last rule of
// the prior page, and Limit caps the page size. The returned token is empty
// when the page is the last one.
func paginateRules(entries []ruleEntry, nextToken string, limit int) (page []ruleEntry, next string) {
	return paginateByCursor(entries, nextToken, limit, func(e ruleEntry) string { return e.Name })
}

// paginateByCursor applies EventBridge's value-cursor pagination over a slice
// sorted by the key returned by keyOf: NextToken resumes after the item whose
// key equals the token, and Limit caps the page size. The returned token is the
// key of the last item on a truncated page, or empty when the page is the last.
func paginateByCursor[T any](items []T, nextToken string, limit int, keyOf func(T) string) (page []T, next string) {
	sort.Slice(items, func(i, j int) bool { return keyOf(items[i]) < keyOf(items[j]) })

	if nextToken != "" {
		start := 0

		for i := range items {
			if keyOf(items[i]) == nextToken {
				start = i + 1

				break
			}
		}

		items = items[start:]
	}

	if limit > 0 && limit < len(items) {
		return items[:limit], keyOf(items[limit-1])
	}

	return items, ""
}

// entryTime converts a PutEvents entry's optional wire-form timestamp (Unix
// epoch seconds) to a time.Time. A nil entry (the caller omitted Time) yields
// the zero time, which the driver defaults to the PutEvents call's own time,
// matching real EventBridge's "if no time stamp is provided" behavior.
func entryTime(epochSeconds *float64) time.Time {
	if epochSeconds == nil {
		return time.Time{}
	}

	return time.Unix(int64(*epochSeconds), 0).UTC()
}

func toTargetJSON(t *ebdriver.Target) targetJSON {
	out := targetJSON{
		ID:        t.ID,
		ARN:       t.ARN,
		Input:     t.Input,
		InputPath: t.InputPath,
		RoleArn:   t.RoleARN,
	}

	if t.InputTransformer != "" {
		out.InputTransformer = json.RawMessage(t.InputTransformer)
	}

	if t.DeadLetterConfig != "" {
		out.DeadLetterConfig = json.RawMessage(t.DeadLetterConfig)
	}

	if t.RetryPolicy != "" {
		out.RetryPolicy = json.RawMessage(t.RetryPolicy)
	}

	if t.HTTPParameters != "" {
		out.HTTPParameters = json.RawMessage(t.HTTPParameters)
	}

	return out
}

func fromTargetJSON(t *targetJSON) ebdriver.Target {
	return ebdriver.Target{
		ID:               t.ID,
		ARN:              t.ARN,
		Input:            t.Input,
		InputPath:        t.InputPath,
		RoleARN:          t.RoleArn,
		InputTransformer: string(t.InputTransformer),
		DeadLetterConfig: string(t.DeadLetterConfig),
		RetryPolicy:      string(t.RetryPolicy),
		HTTPParameters:   string(t.HTTPParameters),
	}
}
