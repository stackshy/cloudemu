// Package servicequotas implements the AWS Service Quotas JSON 1.1 protocol as a
// server.Handler. Point the real aws-sdk-go-v2/service/servicequotas client (or
// the `aws service-quotas` CLI) at a Server registered with this handler and its
// calls run against a quota registry (features/quota): service discovery,
// default and applied quotas at account and resource level, the increase-request
// lifecycle, tags on applied quotas and the quota request template.
//
// Service Quotas uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on
// the X-Amz-Target header, prefix "ServiceQuotasV20190624."). The quotas are not
// enforced against live resource usage.
package servicequotas

import (
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/quota"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
)

const targetPrefix = "ServiceQuotasV20190624."

// Handler serves Service Quotas JSON-RPC requests backed by a quota registry.
type Handler struct {
	reg        *quota.Registry
	accountID  string
	region     string
	identities *awsidentity.Resolver
	routes     map[string]http.HandlerFunc
}

// New returns a Service Quotas handler backed by reg. accountID and region shape
// the QuotaArns returned to clients.
func New(reg *quota.Registry, accountID, region string) *Handler {
	h := &Handler{reg: reg, accountID: accountID, region: region, identities: awsidentity.New(accountID, nil)}
	h.routes = map[string]http.HandlerFunc{
		"ListServices": route(h.listServices),

		"GetServiceQuota":             route(h.getServiceQuota),
		"GetAWSDefaultServiceQuota":   route(h.getDefaultServiceQuota),
		"ListServiceQuotas":           route(h.listServiceQuotas),
		"ListAWSDefaultServiceQuotas": route(h.listDefaultServiceQuotas),

		"RequestServiceQuotaIncrease":                   h.requestIncrease,
		"CreateSupportCase":                             h.createSupportCase,
		"GetRequestedServiceQuotaChange":                route(h.getRequestedChange),
		"ListRequestedServiceQuotaChangeHistory":        route(h.listHistory),
		"ListRequestedServiceQuotaChangeHistoryByQuota": route(h.listHistoryByQuota),

		"ListTagsForResource": route(h.listTags),
		"TagResource":         route(h.tagResource),
		"UntagResource":       route(h.untagResource),

		"AssociateServiceQuotaTemplate":                 route(h.associateTemplate),
		"DisassociateServiceQuotaTemplate":              route(h.disassociateTemplate),
		"GetAssociationForServiceQuotaTemplate":         route(h.getTemplateAssociation),
		"PutServiceQuotaIncreaseRequestIntoTemplate":    route(h.putTemplateRequest),
		"GetServiceQuotaIncreaseRequestFromTemplate":    route(h.getTemplateRequest),
		"DeleteServiceQuotaIncreaseRequestFromTemplate": route(h.deleteTemplateRequest),
		"ListServiceQuotaIncreaseRequestsInTemplate":    route(h.listTemplateRequests),
	}

	return h
}

// SetIdentities wires the resolver that names the Requester of an increase.
// Without one the requester comes from the verified principal or the access key
// alone, so IAM users and sessions STS minted are not recognized.
func (h *Handler) SetIdentities(r *awsidentity.Resolver) { h.identities = r }

// Matches returns true for Service Quotas-shaped requests (X-Amz-Target of
// "ServiceQuotasV20190624.<Operation>"). The prefix is disjoint from every other
// AWS JSON-RPC service, so registration order is unconstrained.
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// ServeHTTP dispatches Service Quotas operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	wire.WriteJSONError(w, http.StatusBadRequest, "UnknownOperationException",
		"unsupported Service Quotas operation: "+r.Header.Get("X-Amz-Target"))
}

// route adapts an operation that needs only its decoded input to an
// http.HandlerFunc: it decodes the request, runs call, and writes the output or
// the mapped error.
func route[Req any](call func(*Req) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req Req
		if !wire.DecodeJSON(w, r, &req) {
			return
		}

		out, err := call(&req)
		respond(w, out, err)
	}
}

func respond(w http.ResponseWriter, out any, err error) {
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, out)
}

// apiError is an error with a specific Service Quotas exception type.
type apiError struct {
	typ string
	msg string
}

func (e *apiError) Error() string { return e.typ + ": " + e.msg }

// as gives err the exception type typ when it carries code. The same canonical
// code means different exceptions in different operations.
func as(err error, code cerrors.Code, typ string) error {
	if err != nil && cerrors.GetCode(err) == code {
		return &apiError{typ: typ, msg: cerrors.Message(err)}
	}

	return err
}

// writeErr maps a registry/validation error to the closest Service Quotas JSON
// error type.
func writeErr(w http.ResponseWriter, err error) {
	var api *apiError
	if errors.As(err, &api) {
		wire.WriteJSONError(w, http.StatusBadRequest, api.typ, api.msg)

		return
	}

	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		wire.WriteJSONError(w, http.StatusBadRequest, "NoSuchResourceException", msg)
	case cerrors.IsInvalidArgument(err):
		wire.WriteJSONError(w, http.StatusBadRequest, "IllegalArgumentException", msg)
	case cerrors.IsAlreadyExists(err):
		wire.WriteJSONError(w, http.StatusBadRequest, "ResourceAlreadyExistsException", msg)
	default:
		wire.WriteJSONError(w, http.StatusInternalServerError, "ServiceException", msg)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return "servicequotas" }
