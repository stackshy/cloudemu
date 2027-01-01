package configservice

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cfgdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// keyGroupBy is the response key naming how an aggregate is grouped.
const keyGroupBy = "GroupByKey"

type aggQueryReq struct {
	ConfigurationAggregatorName string `json:"ConfigurationAggregatorName"`
	NextToken                   string `json:"NextToken"`
	Limit                       int32  `json:"Limit"`
}

func (h *Handler) describeAggregateComplianceByConfigRules(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *aggQueryReq) (any, error) {
		rules, next, err := h.cfg.DescribeAggregateComplianceByConfigRules(
			ctx, req.ConfigurationAggregatorName, pageFrom(req.NextToken, req.Limit))
		if err != nil {
			return nil, err
		}

		type aggRuleJSON struct {
			ConfigRuleName string          `json:"ConfigRuleName,omitempty"`
			Compliance     *complianceJSON `json:"Compliance,omitempty"`
			AccountID      string          `json:"AccountId,omitempty"`
			AwsRegion      string          `json:"AwsRegion,omitempty"`
		}

		out := make([]aggRuleJSON, 0, len(rules))
		for i := range rules {
			out = append(out, aggRuleJSON{
				ConfigRuleName: rules[i].ConfigRuleName,
				Compliance:     &complianceJSON{ComplianceType: rules[i].Compliance},
				AccountID:      h.accountID,
				AwsRegion:      h.region,
			})
		}

		return map[string]any{"AggregateComplianceByConfigRules": out, keyNextToken: next}, nil
	})
}

func (h *Handler) describeAggregateComplianceByConformancePacks(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *aggQueryReq) (any, error) {
		packs, next, err := h.cfg.DescribeAggregateComplianceByConformancePacks(
			ctx, req.ConfigurationAggregatorName, pageFrom(req.NextToken, req.Limit))
		if err != nil {
			return nil, err
		}

		type aggPackJSON struct {
			ConformancePackName string         `json:"ConformancePackName,omitempty"`
			Compliance          map[string]any `json:"Compliance"`
			AccountID           string         `json:"AccountId,omitempty"`
			AwsRegion           string         `json:"AwsRegion,omitempty"`
		}

		out := make([]aggPackJSON, 0, len(packs))
		for i := range packs {
			out = append(out, aggPackJSON{
				ConformancePackName: packs[i].ConformancePackName, AccountID: h.accountID, AwsRegion: h.region,
				Compliance: map[string]any{
					"ComplianceType":        packs[i].Compliance,
					"CompliantRuleCount":    packs[i].CompliantRuleCount,
					"NonCompliantRuleCount": packs[i].NonCompliantRuleCount,
					"TotalRuleCount":        len(packs[i].Rules),
				},
			})
		}

		return map[string]any{"AggregateComplianceByConformancePacks": out, keyNextToken: next}, nil
	})
}

type aggDetailsReq struct {
	ConfigurationAggregatorName string `json:"ConfigurationAggregatorName"`
	ConfigRuleName              string `json:"ConfigRuleName"`
	AccountID                   string `json:"AccountId"`
	AwsRegion                   string `json:"AwsRegion"`
	NextToken                   string `json:"NextToken"`
	Limit                       int32  `json:"Limit"`
}

func (h *Handler) getAggregateComplianceDetailsByConfigRule(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *aggDetailsReq) (any, error) {
		evals, next, err := h.cfg.GetAggregateComplianceDetailsByConfigRule(
			ctx, req.ConfigurationAggregatorName, req.ConfigRuleName, req.AccountID, req.AwsRegion,
			pageFrom(req.NextToken, req.Limit))
		if err != nil {
			return nil, err
		}

		type aggEvalJSON struct {
			evaluationResultJSON
			AccountID string `json:"AccountId"`
			AwsRegion string `json:"AwsRegion"`
		}

		results := evalResults(evals)

		out := make([]aggEvalJSON, 0, len(results))
		for i := range results {
			out = append(out, aggEvalJSON{evaluationResultJSON: results[i], AccountID: h.accountID, AwsRegion: h.region})
		}

		return map[string]any{"AggregateEvaluationResults": out, keyNextToken: next}, nil
	})
}

func (h *Handler) getAggregateConfigRuleComplianceSummary(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *aggQueryReq) (any, error) {
		c, nc, err := h.cfg.GetAggregateConfigRuleComplianceSummary(
			ctx, req.ConfigurationAggregatorName, pageFrom(req.NextToken, req.Limit))
		if err != nil {
			return nil, err
		}

		return map[string]any{
			keyGroupBy: cfgdriver.GroupByAccountID,
			"AggregateComplianceCounts": []map[string]any{
				{"GroupName": h.accountID, "ComplianceSummary": summary(c, nc)},
			},
		}, nil
	})
}

func (h *Handler) getAggregateConformancePackComplianceSummary(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *aggQueryReq) (any, error) {
		c, nc, err := h.cfg.GetAggregateConformancePackComplianceSummary(
			ctx, req.ConfigurationAggregatorName, pageFrom(req.NextToken, req.Limit))
		if err != nil {
			return nil, err
		}

		return map[string]any{
			keyGroupBy: cfgdriver.GroupByAccountID,
			"AggregateConformancePackComplianceSummaries": []map[string]any{
				{"GroupName": h.accountID, "ComplianceSummary": map[string]any{
					"CompliantConformancePackCount": c, "NonCompliantConformancePackCount": nc,
				}},
			},
		}, nil
	})
}

type aggCountsReq struct {
	ConfigurationAggregatorName string `json:"ConfigurationAggregatorName"`
	GroupByKey                  string `json:"GroupByKey"`
	NextToken                   string `json:"NextToken"`
	Limit                       int32  `json:"Limit"`
}

type groupedCountJSON struct {
	GroupName     string `json:"GroupName"`
	ResourceCount int64  `json:"ResourceCount"`
}

func (h *Handler) getAggregateDiscoveredResourceCounts(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *aggCountsReq) (any, error) {
		page := pageFrom(req.NextToken, req.Limit)
		page.Filter = &cfgdriver.Filter{GroupByKey: req.GroupByKey}

		total, counts, next, err := h.cfg.GetAggregateDiscoveredResourceCounts(ctx, req.ConfigurationAggregatorName, page)
		if err != nil {
			return nil, err
		}

		resp := map[string]any{"TotalDiscoveredResources": total, keyNextToken: next}

		if req.GroupByKey != "" {
			groups := make([]groupedCountJSON, 0, len(counts))
			for i := range counts {
				groups = append(groups, groupedCountJSON{GroupName: counts[i].GroupName, ResourceCount: counts[i].Count})
			}

			resp[keyGroupBy] = req.GroupByKey
			resp["GroupedResourceCounts"] = groups
		}

		return resp, nil
	})
}

type aggResourceIdentifierReq struct {
	ConfigurationAggregatorName string                   `json:"ConfigurationAggregatorName"`
	ResourceIdentifier          *aggregateIdentifierJSON `json:"ResourceIdentifier"`
}

func (h *Handler) getAggregateResourceConfig(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *aggResourceIdentifierReq) (any, error) {
		if req.ResourceIdentifier == nil {
			return nil, invalidRequest("ResourceIdentifier is required")
		}

		item, err := h.cfg.GetAggregateResourceConfig(
			ctx, req.ConfigurationAggregatorName,
			req.ResourceIdentifier.ResourceType, req.ResourceIdentifier.ResourceID)
		if err != nil {
			return nil, err
		}

		if !h.isLocal(req.ResourceIdentifier) {
			return nil, cerrors.NewReasonf(cerrors.NotFound, cfgdriver.ExResourceNotDiscovered,
				"resource %s/%s has not been discovered", req.ResourceIdentifier.ResourceType, req.ResourceIdentifier.ResourceID)
		}

		return map[string]any{"ConfigurationItem": itemToWire(item)}, nil
	})
}

type batchGetAggReq struct {
	ConfigurationAggregatorName string                    `json:"ConfigurationAggregatorName"`
	ResourceIdentifiers         []aggregateIdentifierJSON `json:"ResourceIdentifiers"`
}

func (h *Handler) batchGetAggregateResourceConfig(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *batchGetAggReq) (any, error) {
		keys := make([]cfgResourceKey, 0, len(req.ResourceIdentifiers))
		unprocessed := []aggregateIdentifierJSON{}

		for i := range req.ResourceIdentifiers {
			id := &req.ResourceIdentifiers[i]
			if !h.isLocal(id) {
				unprocessed = append(unprocessed, *id)
				continue
			}

			keys = append(keys, cfgResourceKey{
				ResourceType: id.ResourceType, ResourceID: id.ResourceID, ResourceName: id.ResourceName,
			})
		}

		found, unproc, err := h.cfg.BatchGetAggregateResourceConfig(ctx, req.ConfigurationAggregatorName, keys)
		if err != nil {
			return nil, err
		}

		items := make([]configurationItemJSON, 0, len(found))
		for i := range found {
			items = append(items, itemToWire(&found[i]))
		}

		for _, k := range unproc {
			unprocessed = append(unprocessed, h.aggregateIdentifier(k))
		}

		return map[string]any{
			"BaseConfigurationItems": items, "UnprocessedResourceIdentifiers": unprocessed,
		}, nil
	})
}

type aggregateIdentifierJSON struct {
	ResourceType    string `json:"ResourceType"`
	ResourceID      string `json:"ResourceId"`
	ResourceName    string `json:"ResourceName,omitempty"`
	SourceAccountID string `json:"SourceAccountId"`
	SourceRegion    string `json:"SourceRegion"`
}

// isLocal reports whether an identifier is about this account and Region, the
// only source an aggregator has here.
func (h *Handler) isLocal(id *aggregateIdentifierJSON) bool {
	return id.SourceAccountID == h.accountID && id.SourceRegion == h.region
}

func (h *Handler) aggregateIdentifier(k cfgResourceKey) aggregateIdentifierJSON {
	return aggregateIdentifierJSON{
		ResourceType: k.ResourceType, ResourceID: k.ResourceID, ResourceName: k.ResourceName,
		SourceAccountID: h.accountID, SourceRegion: h.region,
	}
}

type listAggResourcesReq struct {
	ConfigurationAggregatorName string `json:"ConfigurationAggregatorName"`
	ResourceType                string `json:"ResourceType"`
	NextToken                   string `json:"NextToken"`
	Limit                       int32  `json:"Limit"`
}

func (h *Handler) listAggregateDiscoveredResources(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listAggResourcesReq) (any, error) {
		keys, next, err := h.cfg.ListAggregateDiscoveredResources(
			ctx, req.ConfigurationAggregatorName, req.ResourceType, pageFrom(req.NextToken, req.Limit))
		if err != nil {
			return nil, err
		}

		out := make([]aggregateIdentifierJSON, 0, len(keys))
		for _, k := range keys {
			out = append(out, h.aggregateIdentifier(k))
		}

		return map[string]any{"ResourceIdentifiers": out, keyNextToken: next}, nil
	})
}

type selectAggReq struct {
	ConfigurationAggregatorName string `json:"ConfigurationAggregatorName"`
	Expression                  string `json:"Expression"`
	NextToken                   string `json:"NextToken"`
	Limit                       int32  `json:"Limit"`
}

func (h *Handler) selectAggregateResourceConfig(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *selectAggReq) (any, error) {
		rows, next, err := h.cfg.SelectAggregateResourceConfig(
			ctx, req.ConfigurationAggregatorName, req.Expression, pageFrom(req.NextToken, req.Limit))
		if err != nil {
			return nil, err
		}

		return selectResp(req.Expression, rows, next), nil
	})
}
