// Package resourceexplorer2 serves the AWS Resource Explorer 2 REST-JSON
// protocol against a *resourcediscovery.Engine.
//
// Resource Explorer maintains stateful Views (saved filter expressions)
// and Indexes (per-region resource catalogs). The provider holds both; this
// handler translates the protocol and routes Search/ListResources through the
// engine.
//
// Filter language: a documented subset of real Resource Explorer query
// syntax. Supported tokens:
//
//	service:<name>          (e.g., service:s3)
//	tag.<key>:<value>       (e.g., tag.env:prod)
//	region:<name>           (e.g., region:us-east-1)
//
// Unknown tokens are tolerated and ignored. Real Resource Explorer supports
// a wider grammar; tighten this as later phases need.
package resourceexplorer2

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rxprov "github.com/stackshy/cloudemu/v2/providers/aws/resourceexplorer2"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// AWS service identifiers used in Resource Explorer ResourceType strings
// and in TagResources/UntagResources ARN routing.
const (
	awsServiceEC2      = "ec2"
	awsServiceS3       = "s3"
	awsServiceDynamoDB = "dynamodb"
	awsServiceLambda   = "lambda"
	awsServiceRDS      = "rds"
	awsServiceSecrets  = "secretsmanager"
	awsServiceECR      = "ecr"
	awsServiceSQS      = "sqs"
	awsServiceSNS      = "sns"
	awsServiceRoute53  = "route53"
	awsServiceLogs     = "logs"
	awsServiceCache    = "elasticache"
	awsServiceELB      = "elasticloadbalancing"
	awsServiceCW       = "cloudwatch"
	awsServiceIAM      = "iam"
	awsServiceRedshift = "redshift"
)

// Portable-API service identifiers as emitted by resourcediscovery walkers.
const (
	portableServiceCompute      = "compute"
	portableServiceNetworking   = "networking"
	portableServiceStorage      = "storage"
	portableServiceDatabase     = "database"
	portableServiceServerless   = "serverless"
	portableServiceRelationalDB = "relationaldb"
	portableServiceSecrets      = "secrets"
	portableServiceContainer    = "containerregistry"
	portableServiceQueue        = "messagequeue"
	portableServiceNotif        = "notification"
	portableServiceDNS          = "dns"
	portableServiceLogging      = "logging"
	portableServiceCache        = "cache"
	portableServiceLB           = "loadbalancer"
	portableServiceMonitoring   = "monitoring"
	portableServiceIAM          = "iam"
	portableServiceRedshift     = "redshift"
)

// ResourceLister is the query surface the handler needs from its inventory. A
// single-region *resourcediscovery.Engine satisfies it, and so does a
// cross-region aggregator that fans List out over every live region's engine.
// That lets the multi-region mux serve an account-wide (aggregator-index)
// Resource Explorer without this handler knowing how many regions exist.
type ResourceLister interface {
	List(ctx context.Context, q resourcediscovery.Query) ([]resourcediscovery.Resource, error)
}

// Handler serves Resource Explorer 2 REST-JSON requests.
type Handler struct {
	engine    ResourceLister
	rx        *rxprov.Mock
	accountID string
}

// New returns a Resource Explorer 2 handler over the region's views and
// indexes in rx. engine is the inventory it queries: a per-region
// *resourcediscovery.Engine, or a cross-region aggregator. accountID is the
// view owner.
func New(engine ResourceLister, rx *rxprov.Mock, accountID string) *Handler {
	return &Handler{engine: engine, rx: rx, accountID: accountID}
}

// Known REST-JSON paths for Resource Explorer 2. The handler matches only
// these exact paths to avoid shadowing S3's REST catch-all.
//
//nolint:gochecknoglobals // immutable lookup table.
var knownPaths = map[string]struct{}{
	"/CreateView":     {},
	"/DeleteView":     {},
	"/ListViews":      {},
	"/GetView":        {},
	"/Search":         {},
	"/ListResources":  {},
	"/ListIndexes":    {},
	"/GetIndex":       {},
	"/CreateIndex":    {},
	"/GetDefaultView": {},
	pathDeleteIndex:   {},

	pathAssociateDefaultView:    {},
	pathDisassociateDefaultView: {},
	pathUpdateView:              {},
}

// Matches returns true for POST requests whose path is one of the known
// Resource Explorer 2 operations.
func (*Handler) Matches(r *http.Request) bool {
	return claimsRequest(r)
}

// signingName is the SigV4 signing name of the service.
const signingName = "resource-explorer-2"

// Routes declares the Resource Explorer REST API, one POST route per
// operation path. /tags is shared with other services, so a tag call is a
// predicate the router tries in declared order.
func (*Handler) Routes() []server.Route {
	paths := slices.Sorted(maps.Keys(knownPaths))
	routes := make([]server.Route, 0, len(paths)+1)

	for _, p := range paths {
		routes = append(routes, server.Route{
			Service:   signingName,
			Match:     server.Match{Template: p, Methods: []string{http.MethodPost}},
			Owns:      claimsRequest,
			Operation: strings.TrimPrefix(p, "/"),
		})
	}

	return append(routes, server.Route{Service: signingName, Owns: claimsRequest})
}

// claimsRequest reports whether r is a request this handler serves.
func claimsRequest(r *http.Request) bool {
	if isTagsRequest(r) {
		return true
	}

	if r.Method != http.MethodPost {
		return false
	}

	_, ok := knownPaths[r.URL.Path]

	return ok
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if isTagsRequest(r) {
		h.serveTags(w, r)
		return
	}

	switch r.URL.Path {
	case "/CreateView":
		h.createView(w, r)
	case "/DeleteView":
		h.deleteView(w, r)
	case "/ListViews":
		h.listViews(w, r)
	case "/GetView":
		h.getView(w, r)
	case "/Search":
		h.search(w, r)
	case "/ListResources":
		h.listResources(w, r)
	case "/ListIndexes":
		h.listIndexes(w, r)
	case "/GetIndex":
		h.getIndex(w, r)
	case "/CreateIndex":
		h.createIndex(w, r)
	case pathDeleteIndex:
		h.deleteIndex(w, r)
	case "/GetDefaultView":
		h.getDefaultView(w, r)
	case pathAssociateDefaultView:
		h.associateDefaultView(w, r)
	case pathDisassociateDefaultView:
		h.disassociateDefaultView(w, r)
	case pathUpdateView:
		h.updateView(w, r)
	default:
		awsjson.WriteError(w, http.StatusNotFound, "ResourceNotFoundException", "unknown path: "+r.URL.Path)
	}
}

func (h *Handler) createView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewName string            `json:"ViewName"`
		Tags     map[string]string `json:"Tags"`
		Filters  struct {
			FilterString string `json:"FilterString"`
		} `json:"Filters"`
		IncludedProperties []includedProperty `json:"IncludedProperties"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	v, err := h.rx.CreateView(req.ViewName, req.Filters.FilterString, propertyNames(req.IncludedProperties), req.Tags)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"View": viewToWire(v, h.accountID),
	})
}

func (h *Handler) deleteView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.rx.DeleteView(req.ViewArn); err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{"ViewArn": req.ViewArn})
}

func (h *Handler) listViews(w http.ResponseWriter, _ *http.Request) {
	wire.WriteJSON(w, map[string]any{"Views": h.rx.ListViews()})
}

func (h *Handler) getView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	v, err := h.rx.GetView(req.ViewArn)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"View": viewToWire(v, h.accountID),
		"Tags": v.Tags,
	})
}

// viewQuery joins a view's FilterString with the request's query. Real
// Resource Explorer treats them as additive AND.
func (h *Handler) viewQuery(viewARN, query string) (string, error) {
	if viewARN == "" {
		return query, nil
	}

	v, err := h.rx.GetView(viewARN)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(v.QueryString + " " + query), nil
}

func (h *Handler) search(w http.ResponseWriter, r *http.Request) {
	var req struct {
		QueryString string `json:"QueryString"`
		ViewArn     string `json:"ViewArn"`
		MaxResults  int    `json:"MaxResults"`
		NextToken   string `json:"NextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	query, err := h.viewQuery(req.ViewArn, req.QueryString)
	if err != nil {
		writeErr(w, err)
		return
	}

	results, err := h.engine.List(r.Context(), parseFilter(query))
	if err != nil {
		writeErr(w, err)
		return
	}

	resources := make([]map[string]any, 0, len(results))
	for i := range results {
		resources = append(resources, resourceToWire(&results[i]))
	}

	wire.WriteJSON(w, map[string]any{
		"Resources": resources,
		"Count":     map[string]any{"TotalResources": len(resources), "Complete": true},
	})
}

func (h *Handler) listResources(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Filters struct {
			FilterString string `json:"FilterString"`
		} `json:"Filters"`
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	query, err := h.viewQuery(req.ViewArn, req.Filters.FilterString)
	if err != nil {
		writeErr(w, err)
		return
	}

	results, err := h.engine.List(r.Context(), parseFilter(query))
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]map[string]any, 0, len(results))
	for i := range results {
		out = append(out, resourceToWire(&results[i]))
	}

	wire.WriteJSON(w, map[string]any{"Resources": out})
}

func (h *Handler) listIndexes(w http.ResponseWriter, _ *http.Request) {
	indexes := h.rx.Indexes()

	out := make([]map[string]any, 0, len(indexes))
	for _, idx := range indexes {
		out = append(out, map[string]any{
			"Arn":    idx.ARN,
			"Region": idx.Region,
			"Type":   idx.Type,
		})
	}

	wire.WriteJSON(w, map[string]any{"Indexes": out})
}

func (h *Handler) getIndex(w http.ResponseWriter, _ *http.Request) {
	idx, err := h.rx.GetIndex()
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"Arn":         idx.ARN,
		"Region":      idx.Region,
		"Type":        idx.Type,
		"State":       "ACTIVE",
		"CreatedAt":   idx.CreatedAt.Format(time.RFC3339),
		"LastUpdated": idx.CreatedAt.Format(time.RFC3339),
		"Tags":        idx.Tags,
	})
}

// createIndex creates the LOCAL index for the calling region. Real Resource
// Explorer requires this before Search; the provider makes one up front, so
// this is idempotent: it returns the existing index rather than erroring.
func (h *Handler) createIndex(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tags map[string]string `json:"Tags"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	idx, err := h.rx.CreateIndex(req.Tags)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"Arn":       idx.ARN,
		"State":     "CREATING",
		"CreatedAt": idx.CreatedAt.Format(time.RFC3339),
	})
}

// getDefaultView returns the region's default view. With none the ViewArn is
// empty, which real Resource Explorer also returns.
func (h *Handler) getDefaultView(w http.ResponseWriter, _ *http.Request) {
	wire.WriteJSON(w, map[string]any{"ViewArn": h.rx.DefaultView()})
}

func viewToWire(v *rxprov.View, owner string) map[string]any {
	props := make([]map[string]any, 0, len(v.Included))
	for _, n := range v.Included {
		props = append(props, map[string]any{"Name": n})
	}

	return map[string]any{
		"ViewArn":            v.ARN,
		"ViewName":           v.Name,
		"Filters":            map[string]any{"FilterString": v.QueryString},
		"IncludedProperties": props,
		"LastUpdatedAt":      v.UpdatedAt.Format(time.RFC3339),
		"Owner":              owner,
		"Scope":              "arn:aws:iam::" + owner + ":root",
	}
}

func resourceToWire(r *resourcediscovery.Resource) map[string]any {
	awsSvc := portableToAWSService(r.Service)

	return map[string]any{
		"Arn":             r.ARN,
		"OwningAccountId": "",
		"Region":          r.Region,
		// Real Resource Explorer reports ResourceType in AWS `service:type` form
		// (e.g. "s3:bucket", "dynamodb:table"), not CloudEmu's internal category.
		"ResourceType": awsSvc + ":" + strings.ToLower(r.Type),
		"Service":      awsSvc,
		"Properties":   []map[string]any{},
	}
}

func portableToAWSService(s string) string {
	switch s {
	case portableServiceCompute, portableServiceNetworking:
		return awsServiceEC2
	case portableServiceStorage:
		return awsServiceS3
	case portableServiceDatabase:
		return awsServiceDynamoDB
	case portableServiceServerless:
		return awsServiceLambda
	case portableServiceRelationalDB:
		return awsServiceRDS
	case portableServiceSecrets:
		return awsServiceSecrets
	case portableServiceContainer:
		return awsServiceECR
	case portableServiceQueue:
		return awsServiceSQS
	case portableServiceNotif:
		return awsServiceSNS
	case portableServiceDNS:
		return awsServiceRoute53
	case portableServiceLogging:
		return awsServiceLogs
	case portableServiceCache:
		return awsServiceCache
	case portableServiceLB:
		return awsServiceELB
	case portableServiceMonitoring:
		return awsServiceCW
	case portableServiceIAM:
		return awsServiceIAM
	case portableServiceRedshift:
		return awsServiceRedshift
	default:
		return s
	}
}

func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusNotFound, "ResourceNotFoundException", msg)
	case cerrors.IsAlreadyExists(err):
		awsjson.WriteError(w, http.StatusConflict, "ConflictException", msg)
	case cerrors.IsInvalidArgument(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalServerException", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
