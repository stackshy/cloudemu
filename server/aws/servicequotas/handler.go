// Package servicequotas implements the AWS Service Quotas JSON 1.1 protocol as a
// server.Handler. Point the real aws-sdk-go-v2/service/servicequotas client (or
// the `aws service-quotas` CLI) at a Server registered with this handler and its
// calls run against the Service Quotas driver, whose provider
// (providers/aws/servicequotas) holds the state: service discovery, default and
// applied quotas at account and resource level, the increase-request lifecycle,
// tags on applied quotas and the quota request template.
//
// Service Quotas uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on
// the X-Amz-Target header, prefix "ServiceQuotasV20190624."). The quotas are not
// enforced against live resource usage.
package servicequotas

import (
	"context"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

const targetPrefix = "ServiceQuotasV20190624."

// Handler serves Service Quotas JSON-RPC requests over a driver.
type Handler struct {
	sq driver.ServiceQuotas
	// identities, when set, resolves who asks for an increase the way STS
	// GetCallerIdentity reports the caller.
	identities *awsidentity.Resolver
	routes     map[string]http.HandlerFunc
}

// New returns a Service Quotas handler over sq.
func New(sq driver.ServiceQuotas) *Handler {
	h := &Handler{sq: sq}
	h.routes = map[string]http.HandlerFunc{
		"ListServices": route(h.listServices),

		"GetServiceQuota":             route(h.getServiceQuota),
		"GetAWSDefaultServiceQuota":   route(h.getDefaultServiceQuota),
		"ListServiceQuotas":           route(h.listServiceQuotas),
		"ListAWSDefaultServiceQuotas": route(h.listDefaultServiceQuotas),

		"RequestServiceQuotaIncrease":                   h.requestIncrease,
		"CreateSupportCase":                             route(h.createSupportCase),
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
// Without one the request has no Requester.
func (h *Handler) SetIdentities(r *awsidentity.Resolver) { h.identities = r }

// signingName is the SigV4 signing name of the service.
const signingName = "servicequotas"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(awsjson.RPC(errorTable()), []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}})
}

// ServeHTTP dispatches Service Quotas operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	writeErr(w, cerrors.New(cerrors.Unimplemented, "unsupported Service Quotas operation: "+r.Header.Get("X-Amz-Target")))
}

// capability returns the driver as the optional interface T, which operation
// needs.
func capability[T any](h *Handler, operation string) (T, error) {
	c, ok := h.sq.(T)
	if !ok {
		return c, unsupported(operation)
	}

	return c, nil
}

// unsupported is the answer to what the driver has no method for.
func unsupported(what string) error {
	return cerrors.Newf(cerrors.Unimplemented, "this driver does not support %s", what)
}

// route adapts an operation that needs only its decoded input to an
// http.HandlerFunc: it decodes the request, runs call, and writes the output or
// the mapped error.
func route[Req any](call func(context.Context, *Req) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req Req
		if !wire.DecodeJSON(w, r, &req) {
			return
		}

		out, err := call(r.Context(), &req)
		if err != nil {
			writeErr(w, err)

			return
		}

		wire.WriteJSON(w, out)
	}
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
