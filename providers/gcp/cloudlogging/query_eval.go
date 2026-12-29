package cloudlogging

import (
	"fmt"
	"hash/fnv"
	"math"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const (
	fieldSeverity  = "severity"
	fieldTimestamp = "timestamp"
	fieldReceive   = "receiveTimestamp"
	fieldLogName   = "logName"
	fieldType      = "type"
	fieldJSON      = "jsonPayload"
	fieldSource    = "sourceLocation"
	fieldProto     = "protoPayload"
	fieldSplit     = "split"
	fieldText      = "textPayload"
	fieldInsertID  = "insertId"
	fieldTrace     = "trace"
	fieldSpanID    = "spanId"
	fieldSampled   = "traceSampled"
	fieldLabels    = "labels"
	fieldResource  = "resource"
	fieldHTTP      = "httpRequest"
	fieldOperation = "operation"

	opEqual    = "="
	opNotEqual = "!="
	opMatch    = "=~"
	opNotMatch = "!~"
	opGE       = ">="
	opLE       = "<="
)

// record is one entry prepared for filtering: the entry and its field tree.
type record struct {
	entry  *driver.GCPLogEntry
	fields map[string]any
}

func newRecord(e *driver.GCPLogEntry) *record {
	f := map[string]any{
		fieldLogName:   e.LogName,
		fieldTimestamp: e.Timestamp.UTC().Format(time.RFC3339Nano),
		fieldReceive:   e.ReceiveTimestamp.UTC().Format(time.RFC3339Nano),
		fieldSeverity:  e.Severity,
		fieldText:      e.TextPayload,
		fieldInsertID:  e.InsertID,
		fieldTrace:     e.Trace,
		fieldSpanID:    e.SpanID,
		fieldSampled:   e.TraceSampled,
	}

	if e.Resource != nil {
		f[fieldResource] = map[string]any{fieldType: e.Resource.Type, fieldLabels: anyMap(e.Resource.Labels)}
	}

	if len(e.Labels) > 0 {
		f[fieldLabels] = anyMap(e.Labels)
	}

	for name, m := range map[string]map[string]any{
		fieldJSON: e.JSONPayload, fieldProto: e.ProtoPayload, fieldHTTP: e.HTTPRequest,
		fieldOperation: e.Operation, fieldSource: e.SourceLocation, fieldSplit: e.Split,
	} {
		if len(m) > 0 {
			f[name] = m
		}
	}

	return &record{entry: e, fields: f}
}

func anyMap(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}

// knownField reports whether name is a top level LogEntry field.
func knownField(name string) bool {
	switch name {
	case fieldLogName, fieldResource, fieldTimestamp, fieldReceive, fieldSeverity, fieldInsertID,
		fieldHTTP, fieldLabels, "metadata", fieldOperation, fieldTrace, fieldSpanID, fieldSampled,
		fieldSource, fieldSplit, fieldText, fieldJSON, fieldProto, "errorGroups":
		return true
	default:
		return false
	}
}

// severityStep is the gap between two LogSeverity numbers.
const severityStep = 100

// severityNames lists LogSeverity in ascending order.
func severityNames() []string {
	return []string{"DEFAULT", "DEBUG", "INFO", "NOTICE", "WARNING", "ERROR", "CRITICAL", "ALERT", "EMERGENCY"}
}

// severityRank returns the LogSeverity number of name.
func severityRank(name string) (int, bool) {
	for i, n := range severityNames() {
		if strings.EqualFold(n, name) {
			return i * severityStep, true
		}
	}

	if v, err := strconv.Atoi(name); err == nil {
		return v, true
	}

	return 0, false
}

// parseTime accepts an RFC 3339 timestamp or a bare date.
func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}

	return time.Parse(time.DateOnly, s)
}

// validate rejects values a typed field cannot hold.
func (c *compareNode) validate() error {
	if len(c.path) != 1 || c.value == "*" {
		return nil
	}

	switch c.path[0] {
	case fieldSeverity:
		if _, ok := severityRank(c.value); !ok {
			return errors.Newf(errors.InvalidArgument, "invalid severity value %q", c.value)
		}
	case fieldTimestamp, fieldReceive:
		if _, err := parseTime(c.value); err != nil && c.op != ":" {
			return errors.Newf(errors.InvalidArgument, "invalid timestamp value %q", c.value)
		}
	}

	return nil
}

func (n andNode) match(r *record) bool {
	for _, c := range n {
		if !c.match(r) {
			return false
		}
	}

	return true
}

func (n orNode) match(r *record) bool {
	for _, c := range n {
		if c.match(r) {
			return true
		}
	}

	return false
}

func (n notNode) match(r *record) bool { return !n.n.match(r) }

func (n globalNode) match(r *record) bool {
	return anyLeaf(r.fields, func(s string) bool { return containsFold(s, n.term) })
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// anyLeaf reports whether pred holds for any scalar in the tree.
func anyLeaf(v any, pred func(string) bool) bool {
	switch t := v.(type) {
	case map[string]any:
		for _, c := range t {
			if anyLeaf(c, pred) {
				return true
			}
		}
	case []any:
		for _, c := range t {
			if anyLeaf(c, pred) {
				return true
			}
		}
	default:
		return pred(scalar(t))
	}

	return false
}

func scalar(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

// lookup returns the values at path. Arrays fan out to their elements.
func lookup(v any, path []string) []any {
	if list, ok := v.([]any); ok {
		out := make([]any, 0, len(list))
		for _, c := range list {
			out = append(out, lookup(c, path)...)
		}

		return out
	}

	if len(path) == 0 {
		return []any{v}
	}

	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}

	c, ok := m[path[0]]
	if !ok {
		return nil
	}

	return lookup(c, path[1:])
}

// match evaluates a comparison. A missing field fails every operator,
// including != and !~.
func (c compareNode) match(r *record) bool {
	if len(c.path) == 1 && c.path[0] == fieldSeverity {
		return c.matchSeverity(r.entry.Severity)
	}

	values := lookup(r.fields, c.path)
	if len(values) == 0 {
		return false
	}

	switch c.op {
	case opNotEqual, opNotMatch:
		positive := c
		positive.op = map[string]string{opNotEqual: opEqual, opNotMatch: opMatch}[c.op]

		return !positive.matchAny(values)
	default:
		return c.matchAny(values)
	}
}

func (c compareNode) matchAny(values []any) bool {
	for _, v := range values {
		if c.matchValue(v) {
			return true
		}
	}

	return false
}

func (c compareNode) matchValue(v any) bool {
	switch c.op {
	case ":":
		return c.has(v)
	case opMatch:
		return c.re.MatchString(scalar(v))
	}

	cmp, ok := c.compare(v)
	if !ok {
		return false
	}

	return opHolds(c.op, cmp)
}

func opHolds(op string, cmp int) bool {
	switch op {
	case opEqual:
		return cmp == 0
	case opNotEqual:
		return cmp != 0
	case ">":
		return cmp > 0
	case opGE:
		return cmp >= 0
	case "<":
		return cmp < 0
	case opLE:
		return cmp <= 0
	default:
		return false
	}
}

// isDefault reports an unset string or bool field.
func isDefault(v any) bool {
	switch x := v.(type) {
	case string:
		return x == ""
	case bool:
		return !x
	default:
		return false
	}
}

// has evaluates ":". "*" tests presence, where a top level field holding its
// default is absent. On a map it also matches a key.
func (c compareNode) has(v any) bool {
	if c.value == "*" {
		return len(c.path) > 1 || !isDefault(v)
	}

	if m, ok := v.(map[string]any); ok {
		if _, found := m[c.value]; found {
			return true
		}
	}

	return anyLeaf(v, func(s string) bool { return containsFold(s, c.value) })
}

// compare orders v against the query value: by time for timestamps, by number
// when both sides are numbers, otherwise case-insensitively as strings.
func (c compareNode) compare(v any) (int, bool) {
	s := scalar(v)

	if c.path[0] == fieldTimestamp || c.path[0] == fieldReceive {
		a, errA := parseTime(s)
		b, errB := parseTime(c.value)

		return a.Compare(b), errA == nil && errB == nil
	}

	a, errA := strconv.ParseFloat(s, 64)
	b, errB := strconv.ParseFloat(c.value, 64)

	if errA == nil && errB == nil {
		switch {
		case a < b:
			return -1, true
		case a > b:
			return 1, true
		default:
			return 0, true
		}
	}

	return strings.Compare(strings.ToLower(s), strings.ToLower(c.value)), true
}

// matchSeverity compares by LogSeverity number; an unset severity is DEFAULT.
func (c compareNode) matchSeverity(severity string) bool {
	if c.value == "*" {
		return severity != ""
	}

	have, _ := severityRank(severity)
	want, ok := severityRank(c.value)

	switch c.op {
	case opMatch:
		return c.re.MatchString(severity)
	case opNotMatch:
		return !c.re.MatchString(severity)
	case ":":
		return containsFold(severity, c.value)
	default:
		return ok && opHolds(c.op, have-want)
	}
}

const (
	fnLogID   = "log_id"
	fnSource  = "source"
	fnSearch  = "search"
	fnSample  = "sample"
	fnIPInNet = "ip_in_net"
)

func (n funcNode) validate(pos int) error {
	want := map[string][2]int{
		fnLogID: {1, 1}, fnSource: {1, 1}, fnSearch: {1, 2}, fnSample: {2, 2}, fnIPInNet: {2, 2},
	}

	arity, ok := want[n.name]
	if !ok {
		return syntaxError(pos, "unsupported function %q", n.name)
	}

	if len(n.args) < arity[0] || len(n.args) > arity[1] {
		return syntaxError(pos, "wrong number of arguments to %s", n.name)
	}

	return nil
}

func (n funcNode) match(r *record) bool {
	switch n.name {
	case fnLogID:
		return logIDOf(r.entry.LogName) == n.args[0]
	case fnSource:
		return strings.HasPrefix(r.entry.LogName, strings.TrimSuffix(n.args[0], "/")+"/logs/")
	case fnSearch:
		return n.search(r)
	case fnSample:
		return n.sample(r)
	default:
		return n.ipInNet(r)
	}
}

// search requires every token of the query to appear in the searched fields.
func (n funcNode) search(r *record) bool {
	var scope any = r.fields
	if len(n.args) > 1 {
		scope = lookup(r.fields, strings.Split(n.args[0], "."))
	}

	for _, tok := range strings.Fields(strings.Trim(n.args[len(n.args)-1], "`")) {
		if !anyLeaf(scope, func(s string) bool { return containsFold(s, tok) }) {
			return false
		}
	}

	return true
}

// sample keeps a deterministic fraction of entries by hashing a field.
func (n funcNode) sample(r *record) bool {
	fraction, err := strconv.ParseFloat(n.args[1], 64)
	if err != nil {
		return false
	}

	values := lookup(r.fields, strings.Split(n.args[0], "."))
	if len(values) == 0 {
		return false
	}

	h := fnv.New32a()
	_, _ = h.Write([]byte(scalar(values[0])))

	return float64(h.Sum32()) <= fraction*math.MaxUint32
}

func (n funcNode) ipInNet(r *record) bool {
	prefix, err := netip.ParsePrefix(n.args[1])
	if err != nil {
		return false
	}

	for _, v := range lookup(r.fields, strings.Split(n.args[0], ".")) {
		if addr, err := netip.ParseAddr(scalar(v)); err == nil && prefix.Contains(addr) {
			return true
		}
	}

	return false
}
