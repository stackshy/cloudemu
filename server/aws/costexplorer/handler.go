// Package costexplorer implements the AWS Cost Explorer JSON 1.1 protocol as a
// server.Handler. Point the real aws-sdk-go-v2/service/costexplorer client (or
// the `aws ce` CLI) at a Server registered with this handler and cost queries
// run against the live in-memory inventory: it prices the resources the
// resource-discovery engine walks with the shared services/pricing model and
// shapes the result into Cost Explorer's ResultsByTime / forecast responses.
//
// Cost Explorer uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on
// the X-Amz-Target header, prefix "AWSInsightsIndexService."). It is a
// read-only handler: services/cost/explorer checks the requests and works out the
// answers.
package costexplorer

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/cost"
	"github.com/stackshy/cloudemu/v2/services/cost/explorer"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

const targetPrefix = "AWSInsightsIndexService."

// Handler serves Cost Explorer JSON-RPC requests backed by a cost inventory.
type Handler struct {
	sp        driver.SavingsPlans // nil: no Savings Plans operations
	accountID string
	routes    map[string]http.HandlerFunc
}

// Option configures a Handler.
type Option func(*Handler)

// WithAccountID sets the account ID used for LINKED_ACCOUNT filter evaluation.
func WithAccountID(accountID string) Option {
	return func(h *Handler) {
		h.accountID = accountID
	}
}

// WithSavingsPlans adds the Savings Plans coverage and utilization operations,
// which report on the plans in sp. accountID is the account the plans belong
// to (the LINKED_ACCOUNT dimension).
func WithSavingsPlans(sp driver.SavingsPlans, accountID string) Option {
	return func(h *Handler) {
		h.sp = sp
		if h.accountID == "" {
			h.accountID = accountID
		}
	}
}

// New returns a Cost Explorer handler backed by inv, the resource inventory the
// cost estimate is derived from (a *resourcediscovery.Engine satisfies it).
func New(inv cost.Inventory, opts ...Option) *Handler {
	h := &Handler{}

	for _, o := range opts {
		o(h)
	}

	var plans explorer.Commitments
	if h.sp != nil {
		plans = h.sp.ListReportCommitments
	}

	ex := explorer.New(inv, plans, h.accountID)

	h.routes = map[string]http.HandlerFunc{
		"GetCostAndUsage":    serve(ex.GetCostAndUsage, costAndUsageBody),
		"GetCostForecast":    serve(ex.GetCostForecast, same[explorer.CostForecastOutput]),
		"GetDimensionValues": serve(ex.GetDimensionValues, dimensionValuesBody),
		"GetTags":            serve(ex.GetTags, same[explorer.TagsOutput]),
	}

	if h.sp != nil {
		h.routes["GetSavingsPlansCoverage"] = serve(ex.GetSavingsPlansCoverage, coverageBody)
		h.routes["GetSavingsPlansUtilization"] = serve(ex.GetSavingsPlansUtilization, same[explorer.SavingsPlansUtilizationOutput])
		h.routes["GetSavingsPlansUtilizationDetails"] = serve(ex.GetSavingsPlansUtilizationDetails, detailsBody)
	}

	return h
}

// signingName is the SigV4 signing name of the service.
const signingName = "ce"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(awsjson.RPC(awsjson.Errors()), []server.Route{
		{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}},
	})
}

// ServeHTTP dispatches Cost Explorer operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	writeErr(w, cerrors.NewReason(cerrors.Unimplemented, codeUnknownOperation,
		"unsupported Cost Explorer operation: "+r.Header.Get("X-Amz-Target")))
}

// serve decodes the JSON request of an operation, runs it, and writes what body
// makes of its result.
func serve[Req, Resp any](op func(context.Context, *Req) (*Resp, error), body func(*Resp) any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req Req
		if !wire.DecodeJSON(w, r, &req) {
			return
		}

		out, err := op(r.Context(), &req)
		if err != nil {
			writeErr(w, err)

			return
		}

		wire.WriteJSON(w, body(out))
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
