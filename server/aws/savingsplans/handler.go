// Package savingsplans implements the AWS Savings Plans API (api version
// 2019-06-28) as a server.Handler. Point the real
// aws-sdk-go-v2/service/savingsplans client (or the `aws savingsplans` CLI) at a
// Server registered with this handler and the plan purchase/describe lifecycle
// runs against an in-memory backend.
//
// Savings Plans speaks REST-JSON with path-based operation dispatch: each
// operation is POST /{OperationName} with a JSON body (no X-Amz-Target). The
// account's plans live in the provider (providers/aws/savingsplans); this
// handler translates the protocol. A purchased plan lands active immediately,
// or queued when its purchaseTime is in the future; DeleteQueuedSavingsPlan
// retires a queued plan to queued-deleted.
package savingsplans

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	spprov "github.com/stackshy/cloudemu/v2/providers/aws/savingsplans"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
)

// Store is the Savings Plans provider surface the handler calls. The
// provider's *savingsplans.API satisfies it.
type Store interface {
	Create(in *spprov.CreateInput) (string, error)
	DeleteQueued(id string) error
	Describe(f *spprov.PlanFilter) []*spprov.Plan
	DescribeOfferings(f *spprov.OfferingFilter) ([]*spprov.Offering, error)
	Offerings() []spprov.Offering
	Tags(arn string) (map[string]string, bool)
	Tag(arn string, tags map[string]string) error
	Untag(arn string, keys []string) error
}

// Handler serves Savings Plans REST-JSON requests over the account's plans.
type Handler struct {
	sp     Store
	routes map[string]http.HandlerFunc
}

// New returns a Savings Plans handler over the account's plans in sp.
func New(sp Store) *Handler {
	h := &Handler{sp: sp}
	h.routes = map[string]http.HandlerFunc{
		"/CreateSavingsPlan":                 h.createSavingsPlan,
		"/DeleteQueuedSavingsPlan":           h.deleteQueuedSavingsPlan,
		"/DescribeSavingsPlans":              h.describeSavingsPlans,
		"/DescribeSavingsPlansOfferings":     h.describeOfferings,
		"/DescribeSavingsPlansOfferingRates": h.describeOfferingRates,
		"/DescribeSavingsPlanRates":          h.describePlanRates,
		"/ListTagsForResource":               h.listTags,
		"/TagResource":                       h.tagResource,
		"/UntagResource":                     h.untagResource,
	}

	return h
}

// Matches returns true for Savings Plans requests: a POST to one of the known
// /{OperationName} paths. The exact-path set keeps dispatch disjoint from the S3
// REST catch-all (no real bucket path is one of these operation names), so this
// handler must register before S3.
func (h *Handler) Matches(r *http.Request) bool {
	return h.claimsRequest(r)
}

// signingName is the SigV4 signing name of the service.
const signingName = "savingsplans"

// Routes declares the Savings Plans REST API, one POST route per operation
// path. The tag paths are shared with Kinesis Video, which registers first,
// so a tag call is a predicate the router tries in declared order.
func (h *Handler) Routes() []server.Route {
	paths := slices.Sorted(maps.Keys(h.routes))
	routes := make([]server.Route, 0, len(paths))

	for _, p := range paths {
		if isSharedTagPath(p) {
			continue
		}

		routes = append(routes, server.Route{
			Service:   signingName,
			Match:     server.Match{Template: p, Methods: []string{http.MethodPost}},
			Owns:      h.claimsRequest,
			Operation: strings.TrimPrefix(p, "/"),
		})
	}

	return append(routes, server.Route{Service: signingName, Owns: h.claimsRequest})
}

// isSharedTagPath reports whether p is a tag operation path Kinesis Video
// serves too.
func isSharedTagPath(p string) bool {
	switch p {
	case "/ListTagsForResource", "/TagResource", "/UntagResource":
		return true
	default:
		return false
	}
}

// claimsRequest reports whether r is a request this handler serves.
func (h *Handler) claimsRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}

	_, ok := h.routes[r.URL.Path]

	return ok
}

// ServeHTTP dispatches on the request path.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if fn, ok := h.routes[r.URL.Path]; ok {
		fn(w, r)

		return
	}

	awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", "unsupported operation: "+r.URL.Path)
}

func (h *Handler) createSavingsPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SavingsPlanOfferingID string            `json:"savingsPlanOfferingId"`
		Commitment            string            `json:"commitment"`
		ClientToken           string            `json:"clientToken"`
		PurchaseTime          *float64          `json:"purchaseTime"` // epoch seconds
		UpfrontPaymentAmount  string            `json:"upfrontPaymentAmount"`
		Tags                  map[string]string `json:"tags"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	in := spprov.CreateInput{
		OfferingID:           req.SavingsPlanOfferingID,
		Commitment:           req.Commitment,
		ClientToken:          req.ClientToken,
		UpfrontPaymentAmount: req.UpfrontPaymentAmount,
		Tags:                 req.Tags,
	}
	if req.PurchaseTime != nil {
		in.PurchaseTime = epochToTime(*req.PurchaseTime)
	}

	id, err := h.sp.Create(&in)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{"savingsPlanId": id})
}

func (h *Handler) deleteQueuedSavingsPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SavingsPlanID string `json:"savingsPlanId"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.sp.DeleteQueued(req.SavingsPlanID); err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{})
}

func (h *Handler) describeSavingsPlans(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Filters         []spprov.Filter `json:"filters"`
		SavingsPlanIDs  []string        `json:"savingsPlanIds"`
		SavingsPlanArns []string        `json:"savingsPlanArns"`
		States          []string        `json:"states"`
		MaxResults      *int            `json:"maxResults"`
		NextToken       string          `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	f := &spprov.PlanFilter{IDs: req.SavingsPlanIDs, ARNs: req.SavingsPlanArns, States: req.States, Attrs: req.Filters}

	// DescribeSavingsPlans documents maxResults 1-1000, so an explicit 0 is
	// invalid; omitted returns every plan.
	pr := pageRequest{minResults: 1, nextToken: req.NextToken}
	if req.MaxResults != nil {
		pr.maxResults, pr.set = *req.MaxResults, true
	}

	plans, next, err := paginate(h.sp.Describe(f), func(p *spprov.Plan) string { return p.ID }, pr)
	if err != nil {
		writeErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(plans))
	for _, p := range plans {
		out = append(out, planToWire(p))
	}

	writePage(w, "savingsPlans", out, next)
}

func (h *Handler) describeOfferings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OfferingIDs    []string        `json:"offeringIds"`
		PaymentOptions []string        `json:"paymentOptions"`
		ProductType    string          `json:"productType"`
		PlanTypes      []string        `json:"planTypes"`
		Durations      []int64         `json:"durations"`
		Currencies     []string        `json:"currencies"`
		Descriptions   []string        `json:"descriptions"`
		ServiceCodes   []string        `json:"serviceCodes"`
		UsageTypes     []string        `json:"usageTypes"`
		Operations     []string        `json:"operations"`
		Filters        []spprov.Filter `json:"filters"`
		MaxResults     int             `json:"maxResults"`
		NextToken      string          `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	matched, err := h.sp.DescribeOfferings(&spprov.OfferingFilter{
		IDs:            req.OfferingIDs,
		PlanTypes:      req.PlanTypes,
		PaymentOptions: req.PaymentOptions,
		Durations:      req.Durations,
		Currencies:     req.Currencies,
		Descriptions:   req.Descriptions,
		ServiceCodes:   req.ServiceCodes,
		UsageTypes:     req.UsageTypes,
		Operations:     req.Operations,
		ProductType:    req.ProductType,
		Attrs:          req.Filters,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	// DescribeSavingsPlansOfferings documents maxResults 0-1000 (0 = all).
	offerings, next, err := paginate(matched, func(o *spprov.Offering) string { return o.ID }, pageRequest{
		maxResults: req.MaxResults, set: true, nextToken: req.NextToken,
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(offerings))
	for _, o := range offerings {
		out = append(out, offeringToWire(o))
	}

	writePage(w, "searchResults", out, next)
}

// writePage writes a describe response: the result list under key, plus
// nextToken only when more results remain (AWS documents it as null on the last
// page).
func writePage(w http.ResponseWriter, key string, items []map[string]any, next string) {
	resp := map[string]any{key: items}
	if next != "" {
		resp["nextToken"] = next
	}

	wire.WriteJSON(w, resp)
}

func (h *Handler) describeOfferingRates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SavingsPlanOfferingIDs []string `json:"savingsPlanOfferingIds"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	offerings := h.sp.Offerings()
	rates := make([]map[string]any, 0, len(offerings))

	for i := range offerings {
		o := &offerings[i]

		if len(req.SavingsPlanOfferingIDs) > 0 && !slices.Contains(req.SavingsPlanOfferingIDs, o.ID) {
			continue
		}

		rates = append(rates, offeringRateToWire(o))
	}

	wire.WriteJSON(w, map[string]any{"searchResults": rates})
}

func (h *Handler) describePlanRates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SavingsPlanID string `json:"savingsPlanId"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	plans := h.sp.Describe(&spprov.PlanFilter{IDs: []string{req.SavingsPlanID}})
	if len(plans) == 0 {
		writeErr(w, cerrors.Newf(cerrors.NotFound, "savings plan not found: %s", req.SavingsPlanID))

		return
	}

	wire.WriteJSON(w, map[string]any{
		"savingsPlanId": req.SavingsPlanID,
		"searchResults": planRatesFor(plans[0]),
	})
}

func (h *Handler) listTags(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string `json:"resourceArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	tags, ok := h.sp.Tags(req.ResourceArn)
	if !ok {
		writeErr(w, cerrors.Newf(cerrors.NotFound, "savings plan not found: %s", req.ResourceArn))

		return
	}

	if tags == nil {
		tags = map[string]string{}
	}

	wire.WriteJSON(w, map[string]any{"tags": tags})
}

func (h *Handler) tagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string            `json:"resourceArn"`
		Tags        map[string]string `json:"tags"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.sp.Tag(req.ResourceArn, req.Tags); err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{})
}

func (h *Handler) untagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string   `json:"resourceArn"`
		TagKeys     []string `json:"tagKeys"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.sp.Untag(req.ResourceArn, req.TagKeys); err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{})
}

// epochToTime converts epoch seconds (the wire form of a Savings Plans timestamp)
// to a UTC time, preserving fractional-second precision.
func epochToTime(sec float64) time.Time {
	const nanosPerSec = float64(time.Second)

	return time.Unix(0, int64(sec*nanosPerSec)).UTC()
}

// writeErr maps a store/validation error to the closest Savings Plans REST-JSON
// error type.
func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		awsjson.WriteError(w, http.StatusNotFound, "ResourceNotFoundException", msg)
	case cerrors.IsInvalidArgument(err), cerrors.IsFailedPrecondition(err):
		awsjson.WriteError(w, http.StatusBadRequest, "ValidationException", msg)
	default:
		awsjson.WriteError(w, http.StatusInternalServerError, "InternalServerException", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
