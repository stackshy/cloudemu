package apigatewayv2

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// AWS/ApiGateway metrics of HTTP APIs. 4xx, 5xx and Count are Count (0 or 1 per
// request); the latencies are Milliseconds and DataProcessed is Bytes. Each
// request is published on {ApiId} and {ApiId, Stage}; with detailed metrics
// enabled it is also published on {ApiId, Method, Resource, Stage}.
const (
	dimAPIID         = "ApiId"
	dimStage         = "Stage"
	metricsNamespace = "AWS/ApiGateway"
	unitCount        = "Count"
	unitMilliseconds = "Milliseconds"
	unitBytes        = "Bytes"

	status4xxMin = 400
	status5xxMin = 500
	status5xxMax = 600

	noIntegration = -1 * time.Millisecond

	msgLogPermission = "Insufficient permissions to enable logging"
	msgLogFormat     = "Access log format must include at least $context.requestId"
	requestIDVar     = "$context.requestId"
	extRequestIDVar  = "$context.extendedRequestId"
)

var (
	logGroupARNRe = regexp.MustCompile(`^arn:aws[a-z-]*:logs:[a-z0-9-]+:[0-9]{12}:log-group:([A-Za-z0-9_/.#-]{1,512})(:\*)?$`)
	contextVarRe  = regexp.MustCompile(`\$context\.[A-Za-z0-9_.\-]+`)
)

// SetMonitoring wires the CloudWatch backend that receives the AWS/ApiGateway
// request metrics. Nil-safe: with no backend nothing is published.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) { m.monitoring = mon }

// SetLogSink wires CloudWatch Logs so stages with access logging write there.
func (m *Mock) SetLogSink(l logdriver.Logging) { m.logs = l }

// copyAccessLog copies the settings; nil and the empty object both mean none,
// which is how an update clears access logging.
func copyAccessLog(a *driver.AccessLogSettings) *driver.AccessLogSettings {
	if a == nil || *a == (driver.AccessLogSettings{}) {
		return nil
	}

	out := *a

	return &out
}

// validateAccessLog checks a stage's access log settings: a log group ARN, a
// format with a request id, and (when CloudWatch Logs is wired) an existing group.
func (m *Mock) validateAccessLog(ctx context.Context, a *driver.AccessLogSettings) error {
	if a == nil || *a == (driver.AccessLogSettings{}) {
		return nil
	}

	group, ok := logGroupName(a.DestinationARN)
	if !ok {
		return badRequest("Invalid ARN specified in the request: %s", a.DestinationARN)
	}

	if !strings.Contains(a.Format, requestIDVar) && !strings.Contains(a.Format, extRequestIDVar) {
		return badRequest(msgLogFormat)
	}

	if m.logs != nil {
		if _, err := m.logs.GetLogGroup(ctx, group); err != nil {
			return badRequest(msgLogPermission)
		}
	}

	return nil
}

// logGroupName extracts the group name from a CloudWatch Logs log group ARN.
func logGroupName(arn string) (string, bool) {
	sub := logGroupARNRe.FindStringSubmatch(arn)
	if sub == nil {
		return "", false
	}

	return sub[1], true
}

func flag(b bool) float64 {
	if b {
		return 1
	}

	return 0
}

func millis(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// requestObs is what the data plane observed about one request.
type requestObs struct {
	apiID       string
	stage       string
	routeKey    string
	requestID   string
	status      int
	latency     time.Duration
	integration time.Duration // noIntegration when no backend was reached
	inBytes     int
	outBytes    int
	detailed    bool
	access      *driver.AccessLogSettings
}

// emitMetrics publishes the request's AWS/ApiGateway metrics.
func (m *Mock) emitMetrics(ctx context.Context, o *requestObs) {
	if m.monitoring == nil || o.stage == "" {
		return
	}

	values := []mondriver.MetricDatum{
		{MetricName: "Count", Value: 1, Unit: unitCount},
		{MetricName: "4xx", Value: flag(o.status >= status4xxMin && o.status < status5xxMin), Unit: unitCount},
		{MetricName: "5xx", Value: flag(o.status >= status5xxMin && o.status < status5xxMax), Unit: unitCount},
		{MetricName: "Latency", Value: millis(o.latency), Unit: unitMilliseconds},
		{MetricName: "DataProcessed", Value: float64(o.inBytes + o.outBytes), Unit: unitBytes},
	}

	if o.integration >= 0 {
		values = append(values, mondriver.MetricDatum{
			MetricName: "IntegrationLatency", Value: millis(o.integration), Unit: unitMilliseconds,
		})
	}

	dimSets := []map[string]string{{dimAPIID: o.apiID}, {dimAPIID: o.apiID, dimStage: o.stage}}

	if o.detailed && o.routeKey != "" {
		method, resource := routeDims(o.routeKey)
		dimSets = append(dimSets, map[string]string{dimAPIID: o.apiID, "Method": method, "Resource": resource, dimStage: o.stage})
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(values)*len(dimSets))

	for _, dims := range dimSets {
		for i := range values {
			v := values[i]
			v.Namespace, v.Dimensions, v.Timestamp = metricsNamespace, dims, now
			data = append(data, v)
		}
	}

	_ = m.monitoring.PutMetricData(ctx, data)
}

// routeDims splits a route key into the Method and Resource dimensions; $default
// reports ANY and $default.
func routeDims(key string) (method, resource string) {
	if mth, path, ok := splitRouteKey(key); ok {
		return mth, path
	}

	return anyMethod, key
}

// writeAccessLog writes one line, built from the stage's format, to its log
// group. The group must already exist: delivery to a deleted group fails in API
// Gateway, so the line is dropped rather than recreating it.
func (m *Mock) writeAccessLog(ctx context.Context, in *driver.InvokeInput, o *requestObs) {
	if m.logs == nil || o.access == nil || o.access.Format == "" {
		return
	}

	group, ok := logGroupName(o.access.DestinationARN)
	if !ok {
		return
	}

	if _, err := m.logs.GetLogGroup(ctx, group); err != nil {
		return
	}

	now := m.opts.Clock.Now().UTC()
	line := renderAccessLog(o.access.Format, m.accessValues(in, o, now))
	stream := now.Format("2006/01/02") + "/" + o.apiID + "/" + o.stage

	if _, err := m.logs.CreateLogStream(ctx, group, stream); err != nil && !cerrors.IsAlreadyExists(err) {
		return
	}

	_ = m.logs.PutLogEvents(ctx, group, stream, []logdriver.LogEvent{{Timestamp: now, Message: line}})
}

// accessValues maps each supported $context variable to its value for a request.
func (m *Mock) accessValues(in *driver.InvokeInput, o *requestObs, now time.Time) map[string]string {
	return map[string]string{
		"$context.requestTimeEpoch": strconv.FormatInt(now.UnixMilli(), 10),
		"$context.requestTime":      now.Format(accessTimeLayout),
		"$context.requestId":        o.requestID, "$context.extendedRequestId": o.requestID,
		"$context.identity.sourceIp": in.SourceIP, "$context.identity.userAgent": in.UserAgent,
		"$context.httpMethod": in.Method, "$context.routeKey": orDefault(o.routeKey, "-"),
		"$context.path": in.Path, "$context.protocol": orDefault(in.Protocol, "HTTP/1.1"),
		"$context.status": strconv.Itoa(o.status), "$context.stage": o.stage, "$context.apiId": o.apiID,
		"$context.responseLength": strconv.Itoa(o.outBytes), "$context.responseLatency": strconv.FormatInt(o.latency.Milliseconds(), 10),
		"$context.integration.latency": intLatency(o), "$context.integrationLatency": intLatency(o),
		"$context.integration.status": intStatus(o), "$context.integrationStatus": intStatus(o),
		"$context.dataProcessed": strconv.Itoa(o.inBytes + o.outBytes),
		"$context.domainName":    in.Host, "$context.accountId": m.opts.AccountID,
	}
}

// renderAccessLog substitutes the $context variables of format in one pass over
// the format only: substituted values are never scanned again, so a client
// value such as "$context.stage" stays literal. Values are JSON-escaped when the
// format is a JSON object and stripped of line breaks otherwise. A variable
// with no value renders as "-".
func renderAccessLog(format string, values map[string]string) string {
	jsonFormat := strings.HasPrefix(strings.TrimSpace(format), "{")

	return contextVarRe.ReplaceAllStringFunc(format, func(match string) string {
		name, rest := longestKnown(match, values)
		if name == "" {
			return "-"
		}

		v := values[name]
		if v == "" {
			v = "-"
		}

		return escapeLogValue(v, jsonFormat) + rest
	})
}

// longestKnown splits match into its longest prefix naming a known variable and
// the leftover characters (such as a trailing "." that belongs to the format).
func longestKnown(match string, values map[string]string) (name, rest string) {
	for end := len(match); end > len("$context."); end-- {
		if _, ok := values[match[:end]]; ok {
			return match[:end], match[end:]
		}
	}

	return "", ""
}

// escapeLogValue makes a client-controlled value safe inside one log line.
func escapeLogValue(v string, jsonFormat bool) string {
	if jsonFormat {
		b, _ := json.Marshal(v)

		return string(b[1 : len(b)-1])
	}

	return strings.NewReplacer("\r", " ", "\n", " ").Replace(v)
}

func intLatency(o *requestObs) string {
	if o.integration < 0 {
		return "-"
	}

	return strconv.FormatInt(o.integration.Milliseconds(), 10)
}

func intStatus(o *requestObs) string {
	if o.integration < 0 {
		return "-"
	}

	return strconv.Itoa(o.status)
}

func newRequestID() string { return idgen.UUID() }
