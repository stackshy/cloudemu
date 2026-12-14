// Package resourceexplorer2 serves the AWS Resource Explorer 2 REST-JSON
// protocol against a *resourcediscovery.Engine.
//
// Resource Explorer maintains stateful Views (saved filter expressions)
// and Indexes (per-region resource catalogs). This handler stores both in
// memory and routes Search/ListResources through the engine.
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
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire"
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

// viewNamePattern is the documented CreateView ViewName constraint.
var viewNamePattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,64}$`)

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
	engine ResourceLister

	accountID string
	region    string

	mu             sync.RWMutex
	views          map[string]*view  // keyed by ViewArn
	viewsByName    map[string]string // ViewName → ViewArn, for collision detection
	indexes        map[string]*index // keyed by region
	defaultViewARN string            // default view, set by AssociateDefaultView; empty when none
}

type view struct {
	ARN         string
	Name        string
	QueryString string
	Included    []string // IncludedProperties names
	Tags        map[string]string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type index struct {
	ARN       string
	Region    string
	Type      string // "LOCAL" or "AGGREGATOR"
	Tags      map[string]string
	CreatedAt time.Time
}

// New returns a Resource Explorer 2 handler. engine is the inventory it queries:
// a per-region *resourcediscovery.Engine, or a cross-region aggregator.
func New(engine ResourceLister, accountID, region string) *Handler {
	h := &Handler{
		engine:      engine,
		accountID:   accountID,
		region:      region,
		views:       make(map[string]*view),
		viewsByName: make(map[string]string),
		indexes:     make(map[string]*index),
	}

	// Real Resource Explorer requires an Index in the calling region before
	// Search works. Bootstrap a LOCAL index for the configured region so
	// SDK clients don't have to call CreateIndex first.
	idxARN := h.indexARN(region)
	h.indexes[region] = &index{
		ARN: idxARN, Region: region, Type: "LOCAL", CreatedAt: time.Now().UTC(),
	}

	return h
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
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "unknown path: "+r.URL.Path)
	}
}

func (h *Handler) createView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewName    string            `json:"ViewName"`
		Tags        map[string]string `json:"Tags"`
		QueryString string            `json:"-"` // Smithy puts this under Filters.FilterString; tolerate either.
		Filters     struct {
			FilterString string `json:"FilterString"`
		} `json:"Filters"`
		IncludedProperties []includedProperty `json:"IncludedProperties"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if msg := validateTags(req.Tags); msg != "" {
		wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", msg)
		return
	}

	if !viewNamePattern.MatchString(req.ViewName) {
		wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", "ViewName must match [a-zA-Z0-9-]{1,64}")
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	// Dedupe by ViewName, not by ARN: every call to viewARN() generates a
	// fresh unique suffix, so a name-only check is the only way to reject
	// duplicates the way real Resource Explorer does.
	if _, exists := h.viewsByName[req.ViewName]; exists {
		wire.WriteJSONError(w, http.StatusConflict, "ConflictException", "view already exists: "+req.ViewName)
		return
	}

	arn := h.viewARN(req.ViewName)
	v := &view{
		ARN:         arn,
		Name:        req.ViewName,
		QueryString: req.Filters.FilterString,
		Included:    propertyNames(req.IncludedProperties),
		Tags:        copyStringMap(req.Tags),
		CreatedAt:   time.Now().UTC(),
	}
	v.UpdatedAt = v.CreatedAt
	h.views[arn] = v
	h.viewsByName[req.ViewName] = arn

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

	h.mu.Lock()
	defer h.mu.Unlock()

	v, ok := h.views[req.ViewArn]
	if !ok {
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "view not found: "+req.ViewArn)
		return
	}

	delete(h.views, req.ViewArn)
	delete(h.viewsByName, v.Name)

	// Deleting the default view leaves the Region without a default until
	// AssociateDefaultView is called again.
	if h.defaultViewARN == req.ViewArn {
		h.defaultViewARN = ""
	}

	wire.WriteJSON(w, map[string]any{"ViewArn": req.ViewArn})
}

func (h *Handler) listViews(w http.ResponseWriter, _ *http.Request) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	arns := make([]string, 0, len(h.views))
	for arn := range h.views {
		arns = append(arns, arn)
	}

	wire.WriteJSON(w, map[string]any{"Views": arns})
}

func (h *Handler) getView(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ViewArn string `json:"ViewArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	h.mu.RLock()
	defer h.mu.RUnlock()

	v, ok := h.views[req.ViewArn]
	if !ok {
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "view not found: "+req.ViewArn)
		return
	}

	wire.WriteJSON(w, map[string]any{
		"View": viewToWire(v, h.accountID),
		"Tags": v.Tags,
	})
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

	query := req.QueryString

	// If a view is referenced, merge its FilterString with the request's
	// QueryString. Real Resource Explorer treats them as additive AND.
	if req.ViewArn != "" {
		h.mu.RLock()
		v, ok := h.views[req.ViewArn]
		h.mu.RUnlock()

		if !ok {
			wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "view not found: "+req.ViewArn)
			return
		}

		query = strings.TrimSpace(v.QueryString + " " + query)
	}

	q := parseFilter(query)

	results, err := h.engine.List(r.Context(), q)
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

	query := req.Filters.FilterString

	if req.ViewArn != "" {
		h.mu.RLock()
		v, ok := h.views[req.ViewArn]
		h.mu.RUnlock()

		if !ok {
			wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "view not found: "+req.ViewArn)
			return
		}

		query = strings.TrimSpace(v.QueryString + " " + query)
	}

	q := parseFilter(query)

	results, err := h.engine.List(r.Context(), q)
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
	h.mu.RLock()
	defer h.mu.RUnlock()

	out := make([]map[string]any, 0, len(h.indexes))
	for _, idx := range h.indexes {
		out = append(out, map[string]any{
			"Arn":    idx.ARN,
			"Region": idx.Region,
			"Type":   idx.Type,
		})
	}

	wire.WriteJSON(w, map[string]any{"Indexes": out})
}

func (h *Handler) getIndex(w http.ResponseWriter, _ *http.Request) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	idx, ok := h.indexes[h.region]
	if !ok {
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", "no index in region: "+h.region)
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
// Explorer requires this before Search; the emulator bootstraps one at New(),
// so this is idempotent: it returns the existing index rather than erroring.
func (h *Handler) createIndex(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tags map[string]string `json:"Tags"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if msg := validateTags(req.Tags); msg != "" {
		wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", msg)
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	idx, ok := h.indexes[h.region]
	if !ok {
		idx = &index{ARN: h.indexARN(h.region), Region: h.region, Type: "LOCAL", CreatedAt: time.Now().UTC()}
		h.indexes[h.region] = idx
	}

	if len(req.Tags) > 0 {
		idx.Tags = copyStringMap(req.Tags)
	}

	wire.WriteJSON(w, map[string]any{
		"Arn":       idx.ARN,
		"State":     "CREATING",
		"CreatedAt": idx.CreatedAt.Format(time.RFC3339),
	})
}

// getDefaultView returns the account's default view. The first view created
// becomes the default (mirroring AWS auto-associating it); with no views the
// ViewArn is empty, which real Resource Explorer also returns.
func (h *Handler) getDefaultView(w http.ResponseWriter, _ *http.Request) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	wire.WriteJSON(w, map[string]any{"ViewArn": h.defaultViewARN})
}

func (h *Handler) viewARN(name string) string {
	return idgen.AWSARN("resource-explorer-2", h.region, h.accountID, "view/"+name+"/"+idgen.UUID())
}

func (h *Handler) indexARN(region string) string {
	return idgen.AWSARN("resource-explorer-2", region, h.accountID, "index/"+idgen.UUID())
}

func viewToWire(v *view, owner string) map[string]any {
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

func copyStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}

	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		wire.WriteJSONError(w, http.StatusNotFound, "ResourceNotFoundException", err.Error())
	case cerrors.IsInvalidArgument(err):
		wire.WriteJSONError(w, http.StatusBadRequest, "ValidationException", err.Error())
	default:
		wire.WriteJSONError(w, http.StatusInternalServerError, "InternalServerException", err.Error())
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return "resource-explorer-2" }
