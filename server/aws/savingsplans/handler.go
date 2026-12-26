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
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

// Handler serves Savings Plans REST-JSON requests over the account's plans.
type Handler struct {
	sp     driver.SavingsPlans
	routes map[string]http.HandlerFunc
}

// New returns a Savings Plans handler over the account's plans in sp.
func New(sp driver.SavingsPlans) *Handler {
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

	in := driver.CreateInput{
		OfferingID:           req.SavingsPlanOfferingID,
		Commitment:           req.Commitment,
		ClientToken:          req.ClientToken,
		UpfrontPaymentAmount: req.UpfrontPaymentAmount,
		Tags:                 req.Tags,
	}
	if req.PurchaseTime != nil {
		in.PurchaseTime = epochToTime(*req.PurchaseTime)
	}

	id, err := h.sp.CreateSavingsPlan(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{keySavingsPlanID: id})
}

func (h *Handler) deleteQueuedSavingsPlan(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SavingsPlanID string `json:"savingsPlanId"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if err := h.sp.DeleteQueuedSavingsPlan(r.Context(), req.SavingsPlanID); err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, map[string]any{})
}

func (h *Handler) describeSavingsPlans(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Filters         []wireFilter `json:"filters"`
		SavingsPlanIDs  []string     `json:"savingsPlanIds"`
		SavingsPlanArns []string     `json:"savingsPlanArns"`
		States          []string     `json:"states"`
		MaxResults      *int         `json:"maxResults"`
		NextToken       string       `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	matched, err := h.sp.DescribeSavingsPlans(r.Context(), &driver.PlanFilter{
		IDs: req.SavingsPlanIDs, ARNs: req.SavingsPlanArns, States: req.States, Attrs: toFilters(req.Filters),
	})
	if err != nil {
		writeErr(w, err)

		return
	}

	// DescribeSavingsPlans documents maxResults 1-1000, so an explicit 0 is
	// invalid; omitted returns every plan.
	pr := pageRequest{minResults: 1, nextToken: req.NextToken}
	if req.MaxResults != nil {
		pr.maxResults, pr.set = *req.MaxResults, true
	}

	plans, next, err := paginate(matched, func(p *driver.Plan) string { return p.ID }, pr)
	if err != nil {
		writeErr(w, err)

		return
	}

	out := make([]map[string]any, 0, len(plans))
	for i := range plans {
		out = append(out, planToWire(&plans[i]))
	}

	writePage(w, "savingsPlans", out, next)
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

func (h *Handler) listTags(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string `json:"resourceArn"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	tags, err := h.sp.ListTagsForResource(r.Context(), req.ResourceArn)
	if err != nil {
		writeErr(w, err)

		return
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

	if err := h.sp.TagResource(r.Context(), req.ResourceArn, req.Tags); err != nil {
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

	if err := h.sp.UntagResource(r.Context(), req.ResourceArn, req.TagKeys); err != nil {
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
