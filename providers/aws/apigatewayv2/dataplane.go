package apigatewayv2

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// Data-plane limits of an HTTP API.
const (
	maxRequestBytes  = 6 << 20
	maxResponseBytes = 10 << 20
)

// LambdaInvoker is the cross-service seam an AWS_PROXY integration uses to invoke
// a Lambda function synchronously. The Lambda mock satisfies it.
type LambdaInvoker interface {
	InvokeSync(ctx context.Context, functionARN string, payload []byte) (output []byte, functionError string, err error)
}

// SetLambdaInvoker wires the Lambda backend for AWS_PROXY integrations. Without
// one, a Lambda integration answers 500 like an unreachable function.
func (m *Mock) SetLambdaInvoker(i LambdaInvoker) { m.lambda = i }

// target is what InvokeAPI resolves under the API lock: copies of the selected
// route, its integration and authorizer, so the backend runs lock-free.
type target struct {
	api         driver.API
	stage       driver.Stage
	stageName   string
	path        string // request path with the stage prefix removed
	match       routeMatch
	route       driver.Route
	integration *driver.Integration
	authorizer  *driver.Authorizer

	requestID          string
	integrationLatency time.Duration // noIntegration until a backend runs
}

// InvokeAPI serves a request to an HTTP API's execute-api endpoint. Failures
// are returned as the HTTP responses API Gateway sends, not as Go errors. Each
// served request publishes AWS/ApiGateway metrics and an access log line.
func (m *Mock) InvokeAPI(ctx context.Context, in *driver.InvokeInput) (*driver.InvokeOutput, error) {
	ad, err := m.getAPI(in.APIID)
	if err != nil || ad.api.ProtocolType != driver.ProtocolHTTP {
		return messageResponse(http.StatusNotFound, "Not Found"), nil
	}

	if ad.api.DisableExecuteAPIEndpoint {
		return messageResponse(http.StatusForbidden, "Forbidden"), nil
	}

	obs := &requestObs{
		apiID: in.APIID, requestID: newRequestID(), integration: noIntegration, inBytes: len(in.Body),
	}
	start := m.opts.Clock.Now()
	resp := m.handle(ctx, ad, in, obs)

	obs.status, obs.outBytes = resp.StatusCode, len(resp.Body)
	obs.latency = m.opts.Clock.Since(start)
	m.emitMetrics(ctx, obs)
	m.writeAccessLog(ctx, in, obs)

	return resp, nil
}

// handle runs one request: size limit, CORS preflight, route selection and the
// integration, recording what it saw in obs.
func (m *Mock) handle(ctx context.Context, ad *apiData, in *driver.InvokeInput, obs *requestObs) *driver.InvokeOutput {
	if len(in.Body) > maxRequestBytes {
		return messageResponse(http.StatusRequestEntityTooLarge, "Request Entity Too Large")
	}

	cors := apiCors(ad)
	if cors != nil && isPreflight(in) {
		return preflightResponse(cors, in)
	}

	t, resp := resolveTarget(ad, in)
	if t != nil {
		obs.stage, obs.routeKey = t.stageName, t.route.RouteKey
		obs.access, obs.detailed = t.stage.AccessLogSettings, detailedMetrics(&t.stage)
		t.requestID = obs.requestID
	}

	if resp == nil {
		resp = m.serve(ctx, in, t)
		obs.integration = t.integrationLatency
	}

	if cors != nil {
		applyCORS(cors, in, resp)
	}

	return resp
}

func detailedMetrics(st *driver.Stage) bool {
	return st.DefaultRouteSettings != nil && st.DefaultRouteSettings.DetailedMetricsEnabled
}

func apiCors(ad *apiData) *driver.Cors {
	ad.mu.RLock()
	defer ad.mu.RUnlock()

	return copyCors(ad.api.CorsConfiguration)
}

func preflightResponse(c *driver.Cors, in *driver.InvokeInput) *driver.InvokeOutput {
	return &driver.InvokeOutput{StatusCode: http.StatusNoContent, Headers: corsHeaders(c, in, true)}
}

// resolveTarget selects the stage and route under the API's read lock. A nil
// target with a response means the request ended before the integration.
func resolveTarget(ad *apiData, in *driver.InvokeInput) (*target, *driver.InvokeOutput) {
	ad.mu.RLock()
	defer ad.mu.RUnlock()

	notFound := messageResponse(http.StatusNotFound, "Not Found")

	st, stageName, path := pickStage(ad.stages, in)
	if st == nil {
		return nil, notFound
	}

	t := &target{api: copyAPI(&ad.api), stage: copyStage(st), stageName: stageName, path: path, integrationLatency: noIntegration}

	if st.DeploymentID == "" {
		return t, notFound
	}

	rec, ok := ad.deployments[st.DeploymentID]
	if !ok {
		return t, notFound
	}

	match, ok := selectRoute(rec.Routes, in.Method, path)
	if !ok {
		return t, notFound
	}

	t.match, t.route = match, copyRoute(match.route)

	if id, ok := strings.CutPrefix(match.route.Target, "integrations/"); ok {
		if ig, ok := rec.Integrations[id]; ok {
			cp := copyIntegration(ig)
			t.integration = &cp
		}
	}

	t.authorizer = frozenAuthorizer(ad, rec, match.route.AuthorizerID)

	return t, nil
}

// frozenAuthorizer returns the authorizer as the stage's deployment captured it;
// a deployment that predates authorizer capture falls back to the live one.
func frozenAuthorizer(ad *apiData, rec *deploymentRecord, id string) *driver.Authorizer {
	if id == "" {
		return nil
	}

	src := rec.Authorizers
	if src == nil {
		src = ad.authorizers
	}

	if az, ok := src[id]; ok {
		cp := copyAuthorizer(az)

		return &cp
	}

	return nil
}

// pickStage is the stage a custom domain mapping named, or else the one the
// request path addresses.
func pickStage(stages map[string]*driver.Stage, in *driver.InvokeInput) (st *driver.Stage, name, rest string) {
	if in.Stage != "" {
		return stages[in.Stage], in.Stage, in.Path
	}

	return selectStage(stages, in.Path)
}

// selectStage picks the stage a request path addresses: a leading path segment
// that names a stage, else the $default stage serving the whole path.
func selectStage(stages map[string]*driver.Stage, path string) (st *driver.Stage, name, rest string) {
	first, remainder, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if s, ok := stages[first]; ok && first != defaultRouteID && first != "" {
		return s, first, "/" + remainder
	}

	return stages[defaultRouteID], defaultRouteID, path
}

// serve runs authorization and the integration for a resolved route.
func (m *Mock) serve(ctx context.Context, in *driver.InvokeInput, t *target) *driver.InvokeOutput {
	claims, resp := m.authorize(in, t)
	if resp != nil {
		return resp
	}

	if t.integration != nil && t.integration.IntegrationSubtype != "" {
		resp := messageResponse(http.StatusInternalServerError, "Internal Server Error")
		resp.Headers[headerUnsupported] = []string{"integration subtype " + t.integration.IntegrationSubtype}

		return resp
	}

	if t.integration == nil || t.integration.IntegrationType != driver.IntegrationAWSProxy {
		return messageResponse(http.StatusInternalServerError, "Internal Server Error")
	}

	return m.serveLambda(ctx, in, t, claims)
}

// messageResponse is API Gateway's own {"message": ...} JSON error.
func messageResponse(status int, msg string) *driver.InvokeOutput {
	return &driver.InvokeOutput{
		StatusCode: status,
		Headers:    map[string][]string{headerContentType: {contentTypeJSON}},
		Body:       []byte(`{"message":"` + msg + `"}`),
	}
}

func (m *Mock) clockNow() time.Time { return m.opts.Clock.Now() }
