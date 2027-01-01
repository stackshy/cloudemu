package configservice

import (
	"context"
	"net/http"

	cfgdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

type cfgEvaluation = cfgdriver.Evaluation

func compliancePage(nextToken string, limit int32, types []string) cfgdriver.Page {
	page := pageFrom(nextToken, limit)
	page.Filter = &cfgdriver.Filter{ComplianceTypes: types}

	return page
}

type complianceByRuleReq struct {
	ConfigRuleNames []string `json:"ConfigRuleNames"`
	ComplianceTypes []string `json:"ComplianceTypes"`
	NextToken       string   `json:"NextToken"`
}

type describeComplianceByRuleResp struct {
	ComplianceByConfigRules []complianceByRuleJSON `json:"ComplianceByConfigRules"`
	NextToken               string                 `json:"NextToken,omitempty"`
}

func (h *Handler) describeComplianceByConfigRule(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *complianceByRuleReq) (any, error) {
		rules, next, err := h.cfg.DescribeComplianceByConfigRule(
			ctx, req.ConfigRuleNames, compliancePage(req.NextToken, 0, req.ComplianceTypes))
		if err != nil {
			return nil, err
		}

		out := make([]complianceByRuleJSON, 0, len(rules))
		for i := range rules {
			out = append(out, complianceByRuleJSON{
				ConfigRuleName: rules[i].ConfigRuleName,
				Compliance:     &complianceJSON{ComplianceType: rules[i].Compliance},
			})
		}

		return describeComplianceByRuleResp{ComplianceByConfigRules: out, NextToken: next}, nil
	})
}

type resourceComplianceReq struct {
	ResourceType    string   `json:"ResourceType"`
	ResourceID      string   `json:"ResourceId"`
	ComplianceTypes []string `json:"ComplianceTypes"`
	NextToken       string   `json:"NextToken"`
	Limit           int32    `json:"Limit"`
}

type complianceByResourceJSON struct {
	ResourceType string          `json:"ResourceType,omitempty"`
	ResourceID   string          `json:"ResourceId,omitempty"`
	Compliance   *complianceJSON `json:"Compliance,omitempty"`
}

type describeComplianceByResourceResp struct {
	ComplianceByResources []complianceByResourceJSON `json:"ComplianceByResources"`
	NextToken             string                     `json:"NextToken,omitempty"`
}

func (h *Handler) describeComplianceByResource(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *resourceComplianceReq) (any, error) {
		items, next, err := h.cfg.DescribeComplianceByResource(
			ctx, req.ResourceType, req.ResourceID, compliancePage(req.NextToken, req.Limit, req.ComplianceTypes))
		if err != nil {
			return nil, err
		}

		out := make([]complianceByResourceJSON, 0, len(items))
		for i := range items {
			out = append(out, complianceByResourceJSON{
				ResourceType: items[i].ResourceType,
				ResourceID:   items[i].ResourceID,
				Compliance:   &complianceJSON{ComplianceType: items[i].Compliance},
			})
		}

		return describeComplianceByResourceResp{ComplianceByResources: out, NextToken: next}, nil
	})
}

type evaluationResultQualifierJSON struct {
	ConfigRuleName string `json:"ConfigRuleName,omitempty"`
	ResourceType   string `json:"ResourceType,omitempty"`
	ResourceID     string `json:"ResourceId,omitempty"`
}

type evaluationResultIdentifierJSON struct {
	EvaluationResultQualifier *evaluationResultQualifierJSON `json:"EvaluationResultQualifier,omitempty"`
	OrderingTimestamp         *float64                       `json:"OrderingTimestamp,omitempty"`
}

type evaluationResultJSON struct {
	EvaluationResultIdentifier *evaluationResultIdentifierJSON `json:"EvaluationResultIdentifier,omitempty"`
	ComplianceType             string                          `json:"ComplianceType,omitempty"`
	ConfigRuleInvokedTime      *float64                        `json:"ConfigRuleInvokedTime,omitempty"`
	ResultRecordedTime         *float64                        `json:"ResultRecordedTime,omitempty"`
	Annotation                 string                          `json:"Annotation,omitempty"`
}

type complianceDetailsResp struct {
	EvaluationResults []evaluationResultJSON `json:"EvaluationResults"`
	NextToken         string                 `json:"NextToken,omitempty"`
}

func (h *Handler) getComplianceDetailsByConfigRule(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *ruleNamePageReq) (any, error) {
		evals, next, err := h.cfg.GetComplianceDetailsByConfigRule(
			ctx, req.ConfigRuleName, compliancePage(req.NextToken, req.Limit, req.ComplianceTypes))
		if err != nil {
			return nil, err
		}

		return complianceDetailsResp{EvaluationResults: evalResults(evals), NextToken: next}, nil
	})
}

func (h *Handler) getComplianceDetailsByResource(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *resourceComplianceReq) (any, error) {
		evals, next, err := h.cfg.GetComplianceDetailsByResource(
			ctx, req.ResourceType, req.ResourceID, compliancePage(req.NextToken, req.Limit, req.ComplianceTypes))
		if err != nil {
			return nil, err
		}

		return complianceDetailsResp{EvaluationResults: evalResults(evals), NextToken: next}, nil
	})
}

type complianceSummaryJSON struct {
	CompliantResourceCount    *countJSON `json:"CompliantResourceCount,omitempty"`
	NonCompliantResourceCount *countJSON `json:"NonCompliantResourceCount,omitempty"`
}

type countJSON struct {
	CappedCount int32 `json:"CappedCount"`
}

type complianceSummaryResp struct {
	ComplianceSummary *complianceSummaryJSON `json:"ComplianceSummary,omitempty"`
}

func (h *Handler) getComplianceSummaryByConfigRule(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, _ *struct{}) (any, error) {
		c, nc, err := h.cfg.GetComplianceSummaryByConfigRule(ctx)
		if err != nil {
			return nil, err
		}

		return complianceSummaryResp{ComplianceSummary: summary(c, nc)}, nil
	})
}

type summaryByTypeReq struct {
	ResourceTypes []string `json:"ResourceTypes"`
}

type summaryByTypeJSON struct {
	ResourceType      string                 `json:"ResourceType,omitempty"`
	ComplianceSummary *complianceSummaryJSON `json:"ComplianceSummary,omitempty"`
}

type summaryByTypeResp struct {
	ComplianceSummariesByResourceType []summaryByTypeJSON `json:"ComplianceSummariesByResourceType"`
}

// getComplianceSummaryByResourceType returns one summary per requested type, or
// one total without a type when the request names none.
func (h *Handler) getComplianceSummaryByResourceType(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *summaryByTypeReq) (any, error) {
		if len(req.ResourceTypes) == 0 {
			c, nc, err := h.cfg.GetComplianceSummaryByResourceType(ctx, nil)
			if err != nil {
				return nil, err
			}

			return summaryByTypeResp{ComplianceSummariesByResourceType: []summaryByTypeJSON{{ComplianceSummary: summary(c, nc)}}}, nil
		}

		summaries, err := h.cfg.GetComplianceSummariesByResourceType(ctx, req.ResourceTypes)
		if err != nil {
			return nil, err
		}

		out := make([]summaryByTypeJSON, 0, len(summaries))
		for _, s := range summaries {
			out = append(out, summaryByTypeJSON{
				ResourceType: s.ResourceType, ComplianceSummary: summary(s.Compliant, s.NonCompliant),
			})
		}

		return summaryByTypeResp{ComplianceSummariesByResourceType: out}, nil
	})
}

// evalResults converts driver evaluations into wire EvaluationResult records,
// each carrying the EvaluationResultIdentifier that consumers key results by.
func evalResults(evals []cfgEvaluation) []evaluationResultJSON {
	out := make([]evaluationResultJSON, 0, len(evals))

	for i := range evals {
		ordering := epochOrNil(evals[i].OrderingTimestamp)
		out = append(out, evaluationResultJSON{
			EvaluationResultIdentifier: &evaluationResultIdentifierJSON{
				EvaluationResultQualifier: &evaluationResultQualifierJSON{
					ConfigRuleName: evals[i].ConfigRuleName,
					ResourceType:   evals[i].ComplianceResourceType,
					ResourceID:     evals[i].ComplianceResourceID,
				},
				OrderingTimestamp: ordering,
			},
			ComplianceType:        evals[i].ComplianceType,
			ConfigRuleInvokedTime: ordering,
			ResultRecordedTime:    ordering,
			Annotation:            evals[i].Annotation,
		})
	}

	return out
}

func summary(compliant, nonCompliant int32) *complianceSummaryJSON {
	return &complianceSummaryJSON{
		CompliantResourceCount:    &countJSON{CappedCount: compliant},
		NonCompliantResourceCount: &countJSON{CappedCount: nonCompliant},
	}
}
