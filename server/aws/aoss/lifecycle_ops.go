package aoss

import (
	"context"
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/aoss/driver"
)

// registerLifecycleRoutes wires the lifecycle policy operations.
func (h *Handler) registerLifecycleRoutes() {
	h.routes["CreateLifecyclePolicy"] = h.createLifecyclePolicy
	h.routes["BatchGetLifecyclePolicy"] = h.batchGetLifecyclePolicy
	h.routes["ListLifecyclePolicies"] = h.listLifecyclePolicies
	h.routes["UpdateLifecyclePolicy"] = h.updateLifecyclePolicy
	h.routes["DeleteLifecyclePolicy"] = h.deleteLifecyclePolicy
	h.routes["BatchGetEffectiveLifecyclePolicy"] = h.batchGetEffectiveLifecyclePolicy
}

type lifecyclePolicyDetailResponse struct {
	Detail policyDetailJSON `json:"lifecyclePolicyDetail"`
}

func (h *Handler) createLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *createPolicyRequest) (any, error) {
		p, err := h.aoss.CreateLifecyclePolicy(ctx, &driver.CreatePolicyInput{
			Type: req.Type, Name: req.Name, Description: req.Description, Policy: json.RawMessage(req.Policy),
		})
		if err != nil {
			return nil, err
		}

		return lifecyclePolicyDetailResponse{toPolicyDetail(p)}, nil
	})
}

type lifecycleIdentifierJSON struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type batchGetLifecyclePolicyRequest struct {
	Identifiers []lifecycleIdentifierJSON `json:"identifiers"`
}

type lifecyclePolicyErrorJSON struct {
	ErrorCode    string `json:"errorCode,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	Name         string `json:"name,omitempty"`
	Type         string `json:"type,omitempty"`
}

func (h *Handler) batchGetLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *batchGetLifecyclePolicyRequest) (any, error) {
		ids := make([]driver.LifecyclePolicyIdentifier, 0, len(req.Identifiers))
		for _, id := range req.Identifiers {
			ids = append(ids, driver.LifecyclePolicyIdentifier{Type: id.Type, Name: id.Name})
		}

		details, errs, err := h.aoss.BatchGetLifecyclePolicy(ctx, ids)
		if err != nil {
			return nil, err
		}

		resp := struct {
			Details []policyDetailJSON         `json:"lifecyclePolicyDetails"`
			Errors  []lifecyclePolicyErrorJSON `json:"lifecyclePolicyErrorDetails"`
		}{make([]policyDetailJSON, 0, len(details)), make([]lifecyclePolicyErrorJSON, 0, len(errs))}

		for i := range details {
			resp.Details = append(resp.Details, toPolicyDetail(&details[i]))
		}

		for _, e := range errs {
			resp.Errors = append(resp.Errors, lifecyclePolicyErrorJSON{
				ErrorCode: e.ErrorCode, ErrorMessage: e.ErrorMessage, Name: e.Name, Type: e.Type,
			})
		}

		return resp, nil
	})
}

func (h *Handler) listLifecyclePolicies(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *listPoliciesRequest) (any, error) {
		policies, next, err := h.aoss.ListLifecyclePolicies(ctx, req.Type, req.Resources,
			driver.Page{NextToken: req.NextToken, MaxResults: req.MaxResults})
		if err != nil {
			return nil, err
		}

		summaries := make([]policySummaryJSON, 0, len(policies))
		for i := range policies {
			summaries = append(summaries, toPolicySummary(&policies[i]))
		}

		return struct {
			Summaries []policySummaryJSON `json:"lifecyclePolicySummaries"`
			NextToken string              `json:"nextToken,omitempty"`
		}{summaries, next}, nil
	})
}

func (h *Handler) updateLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *updatePolicyRequest) (any, error) {
		in := &driver.UpdatePolicyInput{
			Type: req.Type, Name: req.Name, Description: req.Description, PolicyVersion: req.PolicyVersion,
		}

		if req.Policy != nil {
			in.Policy = json.RawMessage(*req.Policy)
		}

		p, err := h.aoss.UpdateLifecyclePolicy(ctx, in)
		if err != nil {
			return nil, err
		}

		return lifecyclePolicyDetailResponse{toPolicyDetail(p)}, nil
	})
}

func (h *Handler) deleteLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *deletePolicyRequest) (any, error) {
		if err := h.aoss.DeleteLifecyclePolicy(ctx, req.Type, req.Name); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

type batchGetEffectiveRequest struct {
	ResourceIdentifiers []struct {
		Resource string `json:"resource"`
		Type     string `json:"type"`
	} `json:"resourceIdentifiers"`
}

type effectiveDetailJSON struct {
	NoMinRetentionPeriod bool   `json:"noMinRetentionPeriod,omitempty"`
	PolicyName           string `json:"policyName"`
	Resource             string `json:"resource"`
	ResourceType         string `json:"resourceType"`
	RetentionPeriod      string `json:"retentionPeriod,omitempty"`
	Type                 string `json:"type"`
}

type effectiveErrorJSON struct {
	ErrorCode    string `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
	Resource     string `json:"resource"`
	Type         string `json:"type"`
}

func (h *Handler) batchGetEffectiveLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, req *batchGetEffectiveRequest) (any, error) {
		policies, ok := h.aoss.(driver.TypedLifecyclePolicies)
		if !ok {
			return nil, cerrors.New(cerrors.Unimplemented, "this driver does not resolve lifecycle policies by type")
		}

		resources := make([]driver.LifecycleResource, 0, len(req.ResourceIdentifiers))
		for _, id := range req.ResourceIdentifiers {
			resources = append(resources, driver.LifecycleResource{Type: id.Type, Resource: id.Resource})
		}

		details, errs, err := policies.EffectiveLifecyclePolicies(ctx, resources)
		if err != nil {
			return nil, err
		}

		resp := struct {
			Details []effectiveDetailJSON `json:"effectiveLifecyclePolicyDetails"`
			Errors  []effectiveErrorJSON  `json:"effectiveLifecyclePolicyErrorDetails"`
		}{make([]effectiveDetailJSON, 0, len(details)), make([]effectiveErrorJSON, 0, len(errs))}

		for _, d := range details {
			resp.Details = append(resp.Details, effectiveDetailJSON{
				NoMinRetentionPeriod: d.NoMinRetentionPeriod, PolicyName: d.PolicyName, Resource: d.Resource,
				ResourceType: d.ResourceType, RetentionPeriod: d.RetentionPeriod, Type: d.Type,
			})
		}

		for _, e := range errs {
			resp.Errors = append(resp.Errors, effectiveErrorJSON{
				ErrorCode: e.ErrorCode, ErrorMessage: e.ErrorMessage, Resource: e.Resource, Type: e.Type,
			})
		}

		return resp, nil
	})
}
