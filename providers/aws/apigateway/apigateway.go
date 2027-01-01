// Package apigateway is an in-memory mock of Amazon API Gateway (REST API v1).
// It models the control plane (RestApi -> Resource tree -> Method ->
// Integration -> Deployment -> Stage) and the data plane: InvokeRoute resolves
// a request's method+path against a deployed stage and, for a Lambda proxy
// integration, invokes the target function through the injected LambdaInvoker
// seam and maps the function's {statusCode,headers,body} back to an HTTP
// response.
package apigateway

import (
	"context"
	"crypto/rand"
	"sort"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/outbound"
	"github.com/stackshy/cloudemu/v2/internal/vtl"
	"github.com/stackshy/cloudemu/v2/services/apigateway/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Compile-time check that Mock implements driver.APIGateway.
var _ driver.APIGateway = (*Mock)(nil)

// idLen is the length of an API Gateway generated id (10 lowercase
// alphanumeric characters), matching the real REST API / resource / deployment
// id shape.
const idLen = 10

// idAlphabet is the character set REST API ids draw from.
const idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

// defaultIntegrationTimeoutMillis is the integration timeout API Gateway applies
// when PutIntegration omits timeoutInMillis (29 seconds), returned verbatim by
// GetIntegration so clients (e.g. Terraform) see no drift.
const defaultIntegrationTimeoutMillis = 29000

// LambdaInvoker is the cross-service seam API Gateway uses to invoke a Lambda
// function synchronously for an AWS_PROXY/AWS integration. It is deliberately
// the recursion-guarded InvokeSync shape (same as the Step Functions
// Task->Lambda seam), returning the function output and a functionError so a
// handler that raised maps to a 502, rather than the fire-and-forget
// InvokeExternal used by S3/SNS/EventBridge. The Lambda mock satisfies it.
type LambdaInvoker interface {
	InvokeSync(ctx context.Context, functionARN string, payload []byte) (output []byte, functionError string, err error)
}

// apiData is one REST API plus its full tree. Every resource, method,
// integration, deployment and stage lives here, so a single edit makes each
// control-plane op atomic and never exposes a half-written tree.
// trees holds, per deployment id, the resource tree captured when that
// deployment was created. A stage serves its deployment's tree, never the live
// resources, so edits stay invisible until the API is redeployed.
type apiData struct {
	api         driver.RestAPI
	resources   map[string]*driver.Resource
	deployments map[string]*driver.Deployment
	trees       map[string]map[string]*driver.Resource
	stages      map[string]*driver.Stage
	docParts    map[string]*driver.DocumentationPart
	docVersions map[string]*docVersion
	apiExt
}

// Mock is an in-memory implementation of Amazon API Gateway.
type Mock struct {
	apis *memstore.Store[*apiData]
	opts *config.Options

	// authCache holds live authorizer decisions, keyed by API id, authorizer
	// id and identity sources.
	authCache *memstore.Store[authDecision]

	// lambda is the AWS_PROXY/AWS invoke seam; nil until SetLambdaInvoker wires
	// the Lambda backend. InvokeRoute is nil-safe when it is unset (returns a
	// 502, matching a Lambda integration whose backend is unreachable).
	lambda LambdaInvoker

	// idReserved, when set, reports ids API Gateway v2 already uses so a new REST
	// API never shares an execute-api host label with an HTTP API.
	idReserved func(id string) bool

	// monitoring, when wired via SetMonitoring, receives the AWS/ApiGateway
	// request metrics real API Gateway publishes for data-plane traffic.
	monitoring mondriver.Monitoring

	// regionMu guards the region-scoped resources that live outside any REST
	// API: client certificates and the account settings.
	regionMu sync.RWMutex
	certs    map[string]*driver.ClientCertificate
	account  driver.Account
	regionExt

	// logs, when wired via SetLogSink, receives stage execution and access logs.
	logs logdriver.Logging

	// httpClient is the outbound seam of HTTP and HTTP_PROXY integrations.
	httpClient outbound.Client

	// templates caches parsed mapping templates by source, so a deployed
	// template is parsed once rather than on every invoke.
	templates *vtl.Cache
}

// templateCacheBytes bounds the memory of the parsed mapping templates kept.
const templateCacheBytes = 64 << 20

// New creates a new API Gateway mock.
func New(opts *config.Options) *Mock {
	return &Mock{
		apis: memstore.New[*apiData](), opts: opts, authCache: memstore.New[authDecision](),
		certs: map[string]*driver.ClientCertificate{}, account: defaultAccount(), regionExt: newRegionExt(),
		templates: vtl.NewCache(templateCacheBytes), httpClient: newBackendClient(),
	}
}

// SetLambdaInvoker wires the Lambda backend so an AWS_PROXY integration invokes
// the target function synchronously through the recursion-guarded seam.
func (m *Mock) SetLambdaInvoker(i LambdaInvoker) { m.lambda = i }

func (m *Mock) now() int64 { return m.opts.Clock.Now().UTC().Unix() }

// genID returns a random 10-character lowercase-alphanumeric id.
func genID() string { return randomID(idLen) }

// randomID returns n random lowercase-alphanumeric characters.
func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)

	for i := range b {
		b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
	}

	return string(b)
}

// getAPI returns the stored API data for id, or a NotFound error.
// editAPI runs fn on a clone of the stored API under the store's lock and
// stores the clone when fn succeeds.
func (m *Mock) editAPI(ad *apiData, fn func(*apiData) error) error {
	found, err := m.apis.Mutate(ad.api.ID, func(p **apiData) error { return fn(*p) })
	if !found {
		return cerrors.Newf(cerrors.NotFound, "Invalid REST API identifier specified %s", ad.api.ID)
	}

	return err
}

func (m *Mock) getAPI(id string) (*apiData, error) {
	ad, ok := m.apis.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid REST API identifier specified %s", id)
	}

	return ad, nil
}

// CreateRestAPI creates a new REST API with an implicit root ("/") resource.
func (m *Mock) CreateRestAPI(_ context.Context, in *driver.CreateRestAPIInput) (*driver.RestAPI, error) {
	if in.Name == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "Name is required")
	}

	apiID := m.newRestAPIID()
	rootID := genID()

	root := &driver.Resource{
		ID: rootID, RestAPIID: apiID, ParentID: "", PathPart: "", Path: "/",
		Methods: map[string]*driver.Method{},
	}

	api := driver.RestAPI{
		ID: apiID, Name: in.Name, Description: in.Description, Version: in.Version,
		CreatedDate: m.now(), RootResourceID: rootID,
		APIKeySource:               orDefault(in.APIKeySource, "HEADER"),
		Tags:                       copyStrMap(in.Tags),
		BinaryMediaTypes:           append([]string(nil), in.BinaryMediaTypes...),
		EndpointConfigurationTypes: endpointTypes(in.EndpointConfigurationTypes),
		DisableExecuteAPIEndpoint:  in.DisableExecuteAPIEndpoint,
		MinimumCompressionSize:     copyIntPtr(in.MinimumCompressionSize),
		Policy:                     in.Policy,
	}

	m.apis.Set(apiID, &apiData{
		api:         api,
		resources:   map[string]*driver.Resource{rootID: root},
		deployments: map[string]*driver.Deployment{},
		trees:       map[string]map[string]*driver.Resource{},
		stages:      map[string]*driver.Stage{},
		docParts:    map[string]*driver.DocumentationPart{},
		docVersions: map[string]*docVersion{},
		apiExt:      newAPIExt(),
	})

	out := copyAPI(&api)

	return &out, nil
}

// GetRestAPIs lists all REST APIs.
func (m *Mock) GetRestAPIs(_ context.Context) ([]driver.RestAPI, error) {
	all := m.apis.All()
	out := make([]driver.RestAPI, 0, len(all))

	for _, ad := range all {
		out = append(out, copyAPI(&ad.api))
	}

	// Deterministic order: oldest first, ties broken by id (the backing map
	// iterates randomly).
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedDate != out[j].CreatedDate {
			return out[i].CreatedDate < out[j].CreatedDate
		}

		return out[i].ID < out[j].ID
	})

	return out, nil
}

// GetRestAPI returns a single REST API.
func (m *Mock) GetRestAPI(_ context.Context, id string) (*driver.RestAPI, error) {
	ad, err := m.getAPI(id)
	if err != nil {
		return nil, err
	}

	out := copyAPI(&ad.api)

	return &out, nil
}

// DeleteRestAPI removes a REST API and its whole tree.
func (m *Mock) DeleteRestAPI(_ context.Context, id string) error {
	if !m.apis.Delete(id) {
		return cerrors.Newf(cerrors.NotFound, "Invalid REST API identifier specified %s", id)
	}

	return nil
}

// orDefault returns v when non-empty, else def.
func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

// orDefaultInt returns v when non-zero, else def.
func orDefaultInt(v, def int) int {
	if v == 0 {
		return def
	}

	return v
}

// endpointTypes defaults the endpoint configuration to EDGE when unset, as the
// real CreateRestApi does.
func endpointTypes(in []string) []string {
	if len(in) == 0 {
		return []string{"EDGE"}
	}

	return append([]string(nil), in...)
}

func copyStrMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}

	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}

	return out
}

// copyAPI returns a deep copy of a RestAPI so callers never share its maps/slices.
func copyAPI(a *driver.RestAPI) driver.RestAPI {
	out := *a
	out.Tags = copyStrMap(a.Tags)
	out.BinaryMediaTypes = append([]string(nil), a.BinaryMediaTypes...)
	out.EndpointConfigurationTypes = append([]string(nil), a.EndpointConfigurationTypes...)
	out.MinimumCompressionSize = copyIntPtr(a.MinimumCompressionSize)

	return out
}

// copyIntPtr returns an independent copy of an *int (nil stays nil).
func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}

	v := *p

	return &v
}

// SetIDReserved wires the check CreateRestAPI uses to avoid ids already taken by
// API Gateway v2 APIs: both flavors share the execute-api host namespace.
func (m *Mock) SetIDReserved(f func(id string) bool) { m.idReserved = f }

// maxIDAttempts bounds the regenerate-on-collision loop.
const maxIDAttempts = 16

// newRestAPIID returns a fresh REST API id that is neither stored nor reserved.
func (m *Mock) newRestAPIID() string {
	id := genID()

	for i := 0; i < maxIDAttempts; i++ {
		_, taken := m.apis.Get(id)
		if !taken && (m.idReserved == nil || !m.idReserved(id)) {
			return id
		}

		id = genID()
	}

	return id
}

// HasRestAPI reports whether a REST API with this id exists.
func (m *Mock) HasRestAPI(id string) bool {
	_, ok := m.apis.Get(id)

	return ok
}
