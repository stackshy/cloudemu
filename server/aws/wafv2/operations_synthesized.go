package wafv2

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	wafdriver "github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

// This file implements WAFv2's read-only catalog and analytics operations. They
// depend on AWS-managed vendor catalogs (managed rule groups/products, mobile
// SDK releases, managed rule sets) or on live request traffic and monetization
// data (sampled requests, top-path/revenue statistics, settlement records) that
// the emulator does not model. Each returns a plausible empty (or, where the SDK
// requires a value, synthesized) result so SDK/CLI calls succeed and round-trip.
// See docs/services.md for the parity note.

const mobileSdkReleaseURLTemplate = "https://waf-mobile-sdk.s3.amazonaws.com/emulated/"

func emptyRaw() []json.RawMessage { return []json.RawMessage{} }

// managedRuleSets returns the driver's managed rule set operations.
func (h *Handler) managedRuleSets() (wafdriver.ManagedRuleSets, error) {
	sets, ok := h.waf.(wafdriver.ManagedRuleSets)
	if !ok {
		return nil, cerrors.New(cerrors.Unimplemented, "managed rule sets are not supported")
	}

	return sets, nil
}

func (h *Handler) describeAllManagedProducts(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return describeManagedProductsResponse{ManagedProducts: emptyRaw()}, nil
	})
}

func (h *Handler) describeManagedProductsByVendor(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *describeManagedProductsByVendorRequest) (any, error) {
		return describeManagedProductsResponse{ManagedProducts: emptyRaw()}, nil
	})
}

func (h *Handler) describeManagedRuleGroup(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, req *describeManagedRuleGroupRequest) (any, error) {
		return describeManagedRuleGroupResponse{
			AvailableLabels: emptyRaw(), ConsumedLabels: emptyRaw(), Rules: emptyRaw(),
			VersionName: req.VersionName,
		}, nil
	})
}

func (h *Handler) generateMobileSdkReleaseURL(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, req *generateMobileSdkReleaseURLRequest) (any, error) {
		url := mobileSdkReleaseURLTemplate + req.Platform + "/" + req.ReleaseVersion

		return generateMobileSdkReleaseURLResponse{URL: url}, nil
	})
}

func (h *Handler) getMobileSdkRelease(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *getMobileSdkReleaseRequest) (any, error) {
		return getMobileSdkReleaseResponse{}, nil
	})
}

func (h *Handler) listMobileSdkReleases(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *listMobileSdkReleasesRequest) (any, error) {
		return listMobileSdkReleasesResponse{ReleaseSummaries: emptyRaw()}, nil
	})
}

func (h *Handler) listAvailableManagedRuleGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return listAvailableManagedRuleGroupsResponse{ManagedRuleGroups: emptyRaw()}, nil
	})
}

func (h *Handler) listAvailableManagedRuleGroupVersions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *listAvailableManagedRuleGroupVersionsRequest) (any, error) {
		return listAvailableManagedRuleGroupVersionsResponse{Versions: emptyRaw()}, nil
	})
}

func (h *Handler) listManagedRuleSets(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return listManagedRuleSetsResponse{ManagedRuleSets: emptyRaw()}, nil
	})
}

func (h *Handler) getManagedRuleSet(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *getManagedRuleSetRequest) (any, error) {
		sets, err := h.managedRuleSets()
		if err != nil {
			return nil, err
		}

		return nil, sets.GetManagedRuleSet(ctx, req.Scope, req.Name, req.ID)
	})
}

func (h *Handler) putManagedRuleSetVersions(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *putManagedRuleSetVersionsRequest) (any, error) {
		sets, err := h.managedRuleSets()
		if err != nil {
			return nil, err
		}

		return nil, sets.PutManagedRuleSetVersions(ctx, req.Scope, req.Name, req.ID)
	})
}

func (h *Handler) updateManagedRuleSetVersionExpiryDate(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *updateManagedRuleSetVersionExpiryDateRequest) (any, error) {
		sets, err := h.managedRuleSets()
		if err != nil {
			return nil, err
		}

		return nil, sets.UpdateManagedRuleSetVersionExpiryDate(ctx, req.Scope, req.Name, req.ID)
	})
}

func (h *Handler) getRateBasedStatementManagedKeys(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *refRequest) (any, error) {
		empty := rateBasedManagedKeysJSON{Addresses: []string{}}

		return getRateBasedStatementManagedKeysResponse{ManagedKeysIPV4: empty, ManagedKeysIPV6: empty}, nil
	})
}

func (h *Handler) getSampledRequests(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *getSampledRequestsRequest) (any, error) {
		in := wafdriver.GetSampledRequestsInput{
			WebACLARN: req.WebACLArn, RuleMetricName: req.RuleMetricName, Scope: req.Scope, MaxItems: req.MaxItems,
		}

		if req.TimeWindow != nil {
			in.StartTime = epochToTime(req.TimeWindow.StartTime)
			in.EndTime = epochToTime(req.TimeWindow.EndTime)
		}

		out, err := h.waf.GetSampledRequests(ctx, in)
		if err != nil {
			return nil, err
		}

		return getSampledRequestsResponse{
			PopulationSize:  out.PopulationSize,
			SampledRequests: emptyRaw(),
			TimeWindow: sampledTimeWindow{
				StartTime: timeToEpoch(out.StartTime), EndTime: timeToEpoch(out.EndTime),
			},
		}, nil
	})
}

func (h *Handler) getTopPathStatisticsByTraffic(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return getTopPathStatisticsByTrafficResponse{PathStatistics: emptyRaw(), TopCategories: emptyRaw()}, nil
	})
}

func (h *Handler) getRevenueStatistics(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return getRevenueStatisticsResponse{RevenuePathStatistics: emptyRaw(), SourceStatistics: emptyRaw()}, nil
	})
}

func (h *Handler) getRevenueStatisticsSummary(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return getRevenueStatisticsSummaryResponse{}, nil
	})
}

func (h *Handler) getRevenueStatisticsTimeSeries(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return getRevenueStatisticsTimeSeriesResponse{DataPoints: emptyRaw()}, nil
	})
}

func (h *Handler) listSettlementRecords(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, _ *scopeRequest) (any, error) {
		return listSettlementRecordsResponse{Settlements: emptyRaw()}, nil
	})
}

func (h *Handler) deleteFirewallManagerRuleGroups(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(_ *Handler, _ context.Context, req *deleteFirewallManagerRuleGroupsRequest) (any, error) {
		// Firewall Manager isn't emulated; there are no FM-managed rule groups to
		// remove, so echo back the presented lock token as the next token.
		return deleteFirewallManagerRuleGroupsResponse{NextWebACLLockToken: req.WebACLLockToken}, nil
	})
}

func epochToTime(sec float64) time.Time {
	if sec == 0 {
		return time.Time{}
	}

	return time.Unix(0, int64(sec*float64(time.Second))).UTC()
}

func timeToEpoch(t time.Time) float64 {
	return float64(t.UnixNano()) / float64(time.Second)
}
