// Package wafv2 implements the AWS WAFv2 JSON 1.1 protocol as a server.Handler.
// Point the real aws-sdk-go-v2/service/wafv2 client (or the `aws wafv2` CLI) at
// a Server registered with this handler and web-ACL, IP-set, rule-group and
// regex-pattern-set operations run against an in-memory WAFv2 driver.
//
// WAFv2 uses the AWS JSON 1.1 wire shape (POST + JSON body dispatched on the
// X-Amz-Target header, prefix "AWSWAF_20190729.").
package wafv2

import (
	"context"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	wafdriver "github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

const targetPrefix = "AWSWAF_20190729."

// Handler serves WAFv2 JSON-RPC requests against a WAFv2 driver.
type Handler struct {
	waf    wafdriver.WAFV2
	routes map[string]http.HandlerFunc
}

// New returns a WAFv2 handler backed by d.
func New(d wafdriver.WAFV2) *Handler {
	h := &Handler{waf: d}
	h.routes = map[string]http.HandlerFunc{
		"CreateWebACL": h.createWebACL,
		"GetWebACL":    h.getWebACL,
		"UpdateWebACL": h.updateWebACL,
		"DeleteWebACL": h.deleteWebACL,
		"ListWebACLs":  h.listWebACLs,

		"CreateIPSet": h.createIPSet,
		"GetIPSet":    h.getIPSet,
		"UpdateIPSet": h.updateIPSet,
		"DeleteIPSet": h.deleteIPSet,
		"ListIPSets":  h.listIPSets,

		"CreateRuleGroup": h.createRuleGroup,
		"GetRuleGroup":    h.getRuleGroup,
		"UpdateRuleGroup": h.updateRuleGroup,
		"DeleteRuleGroup": h.deleteRuleGroup,
		"ListRuleGroups":  h.listRuleGroups,

		"CreateRegexPatternSet": h.createRegexSet,
		"GetRegexPatternSet":    h.getRegexSet,
		"UpdateRegexPatternSet": h.updateRegexSet,
		"DeleteRegexPatternSet": h.deleteRegexSet,
		"ListRegexPatternSets":  h.listRegexSets,

		"AssociateWebACL":        h.associateWebACL,
		"DisassociateWebACL":     h.disassociateWebACL,
		"GetWebACLForResource":   h.getWebACLForResource,
		"ListResourcesForWebACL": h.listResourcesForWebACL,

		"TagResource":         h.tagResource,
		"UntagResource":       h.untagResource,
		"ListTagsForResource": h.listTagsForResource,

		"CheckCapacity": h.checkCapacity,

		"PutLoggingConfiguration":    h.putLoggingConfiguration,
		"GetLoggingConfiguration":    h.getLoggingConfiguration,
		"DeleteLoggingConfiguration": h.deleteLoggingConfiguration,
		"ListLoggingConfigurations":  h.listLoggingConfigurations,

		"PutPermissionPolicy":    h.putPermissionPolicy,
		"GetPermissionPolicy":    h.getPermissionPolicy,
		"DeletePermissionPolicy": h.deletePermissionPolicy,

		"CreateAPIKey":       h.createAPIKey,
		"DeleteAPIKey":       h.deleteAPIKey,
		"ListAPIKeys":        h.listAPIKeys,
		"GetDecryptedAPIKey": h.getDecryptedAPIKey,

		"DescribeAllManagedProducts":      h.describeAllManagedProducts,
		"DescribeManagedProductsByVendor": h.describeManagedProductsByVendor,
		"DescribeManagedRuleGroup":        h.describeManagedRuleGroup,

		"GenerateMobileSdkReleaseUrl": h.generateMobileSdkReleaseURL,
		"GetMobileSdkRelease":         h.getMobileSdkRelease,
		"ListMobileSdkReleases":       h.listMobileSdkReleases,

		"ListAvailableManagedRuleGroups":        h.listAvailableManagedRuleGroups,
		"ListAvailableManagedRuleGroupVersions": h.listAvailableManagedRuleGroupVersions,
		"ListManagedRuleSets":                   h.listManagedRuleSets,
		"GetManagedRuleSet":                     h.getManagedRuleSet,
		"PutManagedRuleSetVersions":             h.putManagedRuleSetVersions,
		"UpdateManagedRuleSetVersionExpiryDate": h.updateManagedRuleSetVersionExpiryDate,

		"GetRateBasedStatementManagedKeys": h.getRateBasedStatementManagedKeys,
		"GetSampledRequests":               h.getSampledRequests,
		"GetTopPathStatisticsByTraffic":    h.getTopPathStatisticsByTraffic,

		"GetRevenueStatistics":           h.getRevenueStatistics,
		"GetRevenueStatisticsSummary":    h.getRevenueStatisticsSummary,
		"GetRevenueStatisticsTimeSeries": h.getRevenueStatisticsTimeSeries,
		"ListSettlementRecords":          h.listSettlementRecords,

		"DeleteFirewallManagerRuleGroups": h.deleteFirewallManagerRuleGroups,
	}

	return h
}

// Matches returns true for WAFv2-shaped requests (X-Amz-Target of
// "AWSWAF_20190729.<Operation>").
func (*Handler) Matches(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)
}

// signingName is the SigV4 signing name of the service.
const signingName = "wafv2"

// Routes declares the X-Amz-Target prefix of the service's JSON protocol.
func (*Handler) Routes() []server.Route {
	return []server.Route{{Service: signingName, Match: server.Match{TargetPrefix: targetPrefix}}}
}

// ServeHTTP dispatches WAFv2 operations based on X-Amz-Target.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), targetPrefix)

	if fn, ok := h.routes[op]; ok {
		fn(w, r)

		return
	}

	awsjson.WriteError(w, http.StatusBadRequest, "UnknownOperationException",
		"unsupported WAFv2 operation: "+r.Header.Get("X-Amz-Target"))
}

// dispatch decodes a JSON request of type Req, invokes call, and writes the
// returned value as JSON (or maps the error).
func dispatch[Req any](
	h *Handler, w http.ResponseWriter, r *http.Request,
	call func(*Handler, context.Context, *Req) (any, error),
) {
	var req Req
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	out, err := call(h, r.Context(), &req)
	if err != nil {
		writeErr(w, err)

		return
	}

	wire.WriteJSON(w, out)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
