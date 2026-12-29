package apigatewayv2

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/textproto"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/internal/apigwcommon"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const (
	headerContentType = "Content-Type"
	headerLambdaStub  = "X-Cloudemu-Lambda-Stub"
	headerUnsupported = "X-Cloudemu-Unsupported"
	contentTypeJSON   = "application/json"
)

// invokeFailureText is the message of the default response to a function that
// failed or timed out.
func invokeFailureText(status int) string {
	if status == driver.StatusGatewayTimeout {
		return "Gateway Timeout"
	}

	return "Internal Server Error"
}

// serveLambda invokes an AWS_PROXY integration and maps the function's response
// by payload format version.
func (m *Mock) serveLambda(ctx context.Context, in *driver.InvokeInput, t *target, jwt *jwtContext) *driver.InvokeOutput {
	serverError := messageResponse(driver.StatusInternalError, "Internal Server Error")

	if m.lambda == nil {
		return serverError
	}

	uri, missing := apigwcommon.ExpandStageVariables(t.integration.IntegrationURI, t.stage.StageVariables)
	if missing != "" {
		return serverError
	}

	format := orDefault(t.integration.PayloadFormatVersion, defaultPayloadFormat)

	event, err := m.buildEvent(in, t, format, jwt)
	if err != nil {
		return serverError
	}

	if len(event) > maxRequestBytes {
		return messageResponse(driver.StatusPayloadTooLarge, "Request Entity Too Large")
	}

	invokeStart := m.opts.Clock.Now()
	out, status := m.invokeFunction(ctx, apigwcommon.ExtractLambdaTarget(uri), event, t.integration.TimeoutInMillis)
	t.integrationLatency = m.opts.Clock.Since(invokeStart)

	if status != 0 {
		return messageResponse(status, invokeFailureText(status))
	}

	resp := mapLambdaResponse(out, format)
	if bytes.Equal(out, event) {
		// A function with no handler or engine echoes its event. Format 2.0 already
		// reads that as a 200 JSON body; serve 1.0 the same way, marked, so the
		// no-code case stays usable instead of a malformed-response 500.
		resp = inferredResponse(out)
		resp.Headers[headerLambdaStub] = []string{trueValue}
	}

	if len(resp.Body) > maxResponseBytes {
		return serverError
	}

	return resp
}

// invokeFunction runs the function under the integration timeout. A non-zero
// status is the gateway error to return instead of a function response.
func (m *Mock) invokeFunction(ctx context.Context, target string, event []byte, timeoutMillis int) (out []byte, status int) {
	if timeoutMillis > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeoutMillis)*time.Millisecond)
		defer cancel()
	}

	out, fnErr, invErr := m.lambda.InvokeSync(ctx, target, event)
	if errors.Is(invErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, driver.StatusGatewayTimeout
	}

	if invErr != nil || fnErr != "" {
		return nil, driver.StatusInternalError
	}

	return out, 0
}

// buildEvent assembles the proxy event for payload format version 2.0 or 1.0.
func (m *Mock) buildEvent(in *driver.InvokeInput, t *target, format string, jwt *jwtContext) ([]byte, error) {
	body, b64 := encodeBody(in.Body)
	now := m.clockNow().UTC()
	query, _ := url.ParseQuery(in.RawQuery)
	pathParams := nilIfEmpty(t.match.params)
	stageVars := nilIfEmpty(t.stage.StageVariables)
	host := in.Host
	prefix, _, _ := strings.Cut(host, ".")
	reqID := orDefault(t.requestID, idgen.UUID())

	if format == payloadFormatV1 {
		return json.Marshal(eventV1{
			Version: payloadFormatV1, Resource: routeResource(t), Path: in.Path, HTTPMethod: in.Method,
			Headers: firstValues(in.Headers), MultiValueHeaders: in.Headers,
			QueryStringParameters: firstValues(query), MultiValueQueryStringParameters: map[string][]string(query),
			PathParameters: pathParams, StageVariables: stageVars, Body: body, IsBase64Encoded: b64,
			RequestContext: contextV1{
				AccountID: m.opts.AccountID, APIID: t.api.APIID, DomainName: host, DomainPrefix: prefix,
				ExtendedRequestID: reqID, HTTPMethod: in.Method, Path: in.Path, Protocol: in.Protocol,
				RequestID: reqID, RequestTime: now.Format(accessTimeLayout), RequestTimeEpoch: now.UnixMilli(),
				ResourcePath: routeResource(t), Stage: t.stageName, RouteKey: t.route.RouteKey,
				Identity:   identityV1{SourceIP: in.SourceIP, UserAgent: in.UserAgent},
				Authorizer: authV1(jwt),
			},
		})
	}

	rc := contextV2{
		AccountID: m.opts.AccountID, APIID: t.api.APIID, DomainName: host, DomainPrefix: prefix,
		HTTP:      httpV2{Method: in.Method, Path: in.Path, Protocol: in.Protocol, SourceIP: in.SourceIP, UserAgent: in.UserAgent},
		RequestID: reqID, RouteKey: t.route.RouteKey, Stage: t.stageName,
		Time: now.Format(accessTimeLayout), TimeEpoch: now.UnixMilli(),
	}
	if jwt != nil {
		rc.Authorizer = &authorizerV2{JWT: jwt}
	}

	headers, cookies := headersV2(in.Headers)

	return json.Marshal(eventV2{
		Version: payloadFormatV2, RouteKey: t.route.RouteKey, RawPath: in.Path, RawQueryString: in.RawQuery,
		Cookies: cookies, Headers: headers, QueryStringParameters: joinedValues(query),
		RequestContext: rc, Body: body, PathParameters: pathParams, IsBase64Encoded: b64, StageVariables: stageVars,
	})
}

// accessTimeLayout is the requestContext time format, e.g. 12/Mar/2020:19:03:58 +0000.
const accessTimeLayout = "02/Jan/2006:15:04:05 -0700"

type eventV2 struct {
	Version               string            `json:"version"`
	RouteKey              string            `json:"routeKey"`
	RawPath               string            `json:"rawPath"`
	RawQueryString        string            `json:"rawQueryString"`
	Cookies               []string          `json:"cookies,omitempty"`
	Headers               map[string]string `json:"headers"`
	QueryStringParameters map[string]string `json:"queryStringParameters,omitempty"`
	RequestContext        contextV2         `json:"requestContext"`
	Body                  string            `json:"body,omitempty"`
	PathParameters        map[string]string `json:"pathParameters,omitempty"`
	IsBase64Encoded       bool              `json:"isBase64Encoded"`
	StageVariables        map[string]string `json:"stageVariables,omitempty"`
}

type contextV2 struct {
	AccountID    string        `json:"accountId"`
	APIID        string        `json:"apiId"`
	Authorizer   *authorizerV2 `json:"authorizer,omitempty"`
	DomainName   string        `json:"domainName"`
	DomainPrefix string        `json:"domainPrefix"`
	HTTP         httpV2        `json:"http"`
	RequestID    string        `json:"requestId"`
	RouteKey     string        `json:"routeKey"`
	Stage        string        `json:"stage"`
	Time         string        `json:"time"`
	TimeEpoch    int64         `json:"timeEpoch"`
}

type authorizerV2 struct {
	JWT *jwtContext `json:"jwt,omitempty"`
}

type httpV2 struct {
	Method    string `json:"method"`
	Path      string `json:"path"`
	Protocol  string `json:"protocol"`
	SourceIP  string `json:"sourceIp"`
	UserAgent string `json:"userAgent"`
}

type eventV1 struct {
	Version                         string              `json:"version"`
	Resource                        string              `json:"resource"`
	Path                            string              `json:"path"`
	HTTPMethod                      string              `json:"httpMethod"`
	Headers                         map[string]string   `json:"headers"`
	MultiValueHeaders               map[string][]string `json:"multiValueHeaders"`
	QueryStringParameters           map[string]string   `json:"queryStringParameters"`
	MultiValueQueryStringParameters map[string][]string `json:"multiValueQueryStringParameters"`
	RequestContext                  contextV1           `json:"requestContext"`
	PathParameters                  map[string]string   `json:"pathParameters"`
	StageVariables                  map[string]string   `json:"stageVariables"`
	Body                            string              `json:"body"`
	IsBase64Encoded                 bool                `json:"isBase64Encoded"`
}

type contextV1 struct {
	AccountID         string         `json:"accountId"`
	APIID             string         `json:"apiId"`
	Authorizer        map[string]any `json:"authorizer,omitempty"`
	DomainName        string         `json:"domainName"`
	DomainPrefix      string         `json:"domainPrefix"`
	ExtendedRequestID string         `json:"extendedRequestId"`
	HTTPMethod        string         `json:"httpMethod"`
	Identity          identityV1     `json:"identity"`
	Path              string         `json:"path"`
	Protocol          string         `json:"protocol"`
	RequestID         string         `json:"requestId"`
	RequestTime       string         `json:"requestTime"`
	RequestTimeEpoch  int64          `json:"requestTimeEpoch"`
	ResourcePath      string         `json:"resourcePath"`
	Stage             string         `json:"stage"`
	RouteKey          string         `json:"routeKey"`
}

type identityV1 struct {
	SourceIP  string `json:"sourceIp"`
	UserAgent string `json:"userAgent"`
}

func authV1(jwt *jwtContext) map[string]any {
	if jwt == nil {
		return nil
	}

	return map[string]any{"claims": jwt.Claims, "scopes": jwt.Scopes}
}

// routeResource is the path part of the matched route key, "/$default" for the
// $default route.
func routeResource(t *target) string {
	if _, p, ok := splitRouteKey(t.route.RouteKey); ok {
		return p
	}

	return "/" + defaultRouteID
}

// encodeBody returns the body as text, base64-encoded when it is not valid UTF-8.
func encodeBody(b []byte) (string, bool) {
	if utf8.Valid(b) {
		return string(b), false
	}

	return base64.StdEncoding.EncodeToString(b), true
}

// headersV2 lowercases header names, joins repeated values with commas and moves
// the cookie header into the cookies list.
func headersV2(h map[string][]string) (headers map[string]string, cookies []string) {
	out := make(map[string]string, len(h))

	for k, vs := range h {
		lk := strings.ToLower(k)
		if lk == "cookie" {
			for _, v := range vs {
				for _, c := range strings.Split(v, ";") {
					if c = strings.TrimSpace(c); c != "" {
						cookies = append(cookies, c)
					}
				}
			}

			continue
		}

		out[lk] = strings.Join(vs, ",")
	}

	return out, cookies
}

func joinedValues(q url.Values) map[string]string {
	if len(q) == 0 {
		return nil
	}

	out := make(map[string]string, len(q))
	for k, v := range q {
		out[k] = strings.Join(v, ",")
	}

	return out
}

func firstValues(m map[string][]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	out := make(map[string]string, len(m))

	for k, v := range m {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}

	return out
}

func nilIfEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	return m
}

// lambdaResponse is the proxy response shape both payload formats share.
type lambdaResponse struct {
	StatusCode        *int                `json:"statusCode"`
	Headers           map[string]string   `json:"headers"`
	MultiValueHeaders map[string][]string `json:"multiValueHeaders"`
	Cookies           []string            `json:"cookies"`
	Body              string              `json:"body"`
	IsBase64Encoded   bool                `json:"isBase64Encoded"`
}

// mapLambdaResponse interprets the function output. Format 2.0 infers a 200
// response from valid JSON that has no statusCode; format 1.0 requires the full
// shape. Anything else is the 500 API Gateway returns.
func mapLambdaResponse(out []byte, format string) *driver.InvokeOutput {
	serverError := messageResponse(driver.StatusInternalError, "Internal Server Error")

	if !json.Valid(out) {
		return serverError
	}

	var lr lambdaResponse

	isObject := json.Unmarshal(out, &lr) == nil

	if !isObject || lr.StatusCode == nil {
		if format == payloadFormatV1 {
			return serverError
		}

		return inferredResponse(out)
	}

	status := *lr.StatusCode
	if status < 100 || status > 599 {
		return serverError
	}

	return explicitResponse(&lr, status, format)
}

// inferredResponse is the 2.0 response for valid JSON without a statusCode: a
// JSON string is sent as its text, anything else as its JSON text.
func inferredResponse(out []byte) *driver.InvokeOutput {
	body := bytes.TrimSpace(out)

	var s string
	if json.Unmarshal(body, &s) == nil {
		body = []byte(s)
	}

	return &driver.InvokeOutput{
		StatusCode: driver.StatusOK,
		Headers:    map[string][]string{headerContentType: {contentTypeJSON}},
		Body:       body,
	}
}

func explicitResponse(lr *lambdaResponse, status int, format string) *driver.InvokeOutput {
	resp := &driver.InvokeOutput{StatusCode: status, Headers: map[string][]string{}, Body: []byte(lr.Body)}

	if lr.IsBase64Encoded {
		raw, err := base64.StdEncoding.DecodeString(lr.Body)
		if err != nil {
			return messageResponse(driver.StatusInternalError, "Internal Server Error")
		}

		resp.Body = raw
	}

	for k, v := range lr.Headers {
		resp.Headers[textproto.CanonicalMIMEHeaderKey(k)] = []string{v}
	}

	for k, vs := range lr.MultiValueHeaders {
		resp.Headers[textproto.CanonicalMIMEHeaderKey(k)] = vs
	}

	if format == payloadFormatV2 {
		if len(lr.Cookies) > 0 {
			resp.Headers["Set-Cookie"] = lr.Cookies
		}

		if _, ok := resp.Headers[headerContentType]; !ok {
			resp.Headers[headerContentType] = []string{contentTypeJSON}
		}
	}

	return resp
}
