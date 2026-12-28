package ecr

import (
	"encoding/json"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// ECR carries a lifecycle policy as a JSON document string (lifecyclePolicyText)
// rather than a structured field. These types model that document so it can be
// mapped to and from the portable driver's LifecyclePolicy.
type lifecyclePolicyText struct {
	Rules []lifecycleRuleText `json:"rules"`
}

type lifecycleRuleText struct {
	RulePriority int                `json:"rulePriority"`
	Description  string             `json:"description,omitempty"`
	Selection    lifecycleSelection `json:"selection"`
	Action       lifecycleAction    `json:"action"`
}

type lifecycleSelection struct {
	TagStatus      string   `json:"tagStatus"`
	TagPatternList []string `json:"tagPatternList,omitempty"`
	TagPrefixList  []string `json:"tagPrefixList,omitempty"`
	CountType      string   `json:"countType"`
	CountNumber    int      `json:"countNumber"`
}

type lifecycleAction struct {
	Type string `json:"type"`
}

func (h *Handler) putLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName      string `json:"repositoryName"`
		LifecyclePolicyText string `json:"lifecyclePolicyText"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	policy, err := parseLifecyclePolicyText(req.LifecyclePolicyText)
	if err != nil {
		awsjson.WriteError(w, http.StatusBadRequest, "InvalidParameterException", err.Error())
		return
	}

	if err := h.registry.PutLifecyclePolicy(r.Context(), req.RepositoryName, policy); err != nil {
		writeErr(w, err)
		return
	}

	resp := map[string]any{
		"repositoryName":      req.RepositoryName,
		"lifecyclePolicyText": req.LifecyclePolicyText,
	}

	if repo, err := h.registry.GetRepository(r.Context(), req.RepositoryName); err == nil {
		resp["registryId"] = repo.RegistryID
	}

	wire.WriteJSON(w, resp)
}

func (h *Handler) getLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName string `json:"repositoryName"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	policy, err := h.registry.GetLifecyclePolicy(r.Context(), req.RepositoryName)
	h.writeLifecyclePolicyResult(w, r, req.RepositoryName, policy, err)
}

func (h *Handler) deleteLifecyclePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName string `json:"repositoryName"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	policy, err := h.registry.DeleteLifecyclePolicy(r.Context(), req.RepositoryName)
	h.writeLifecyclePolicyResult(w, r, req.RepositoryName, policy, err)
}

// writeLifecyclePolicyResult renders the shared Get/DeleteLifecyclePolicy
// response: the policy body plus the owning registryId, or the exception that
// distinguishes a missing repository from a repository with no policy.
func (h *Handler) writeLifecyclePolicyResult(
	w http.ResponseWriter, r *http.Request, repositoryName string, policy *crdriver.LifecyclePolicy, err error,
) {
	if err != nil {
		// A missing repository is RepositoryNotFoundException; a repository with
		// no lifecycle policy is LifecyclePolicyNotFoundException.
		if _, repoErr := h.registry.GetRepository(r.Context(), repositoryName); repoErr != nil {
			writeErr(w, repoErr)
			return
		}

		awsjson.WriteError(w, http.StatusBadRequest, "LifecyclePolicyNotFoundException", cerrors.Message(err))

		return
	}

	text, err := marshalLifecyclePolicyText(policy)
	if err != nil {
		awsjson.WriteError(w, http.StatusInternalServerError, "ServerException", err.Error())
		return
	}

	resp := map[string]any{
		"repositoryName":      repositoryName,
		"lifecyclePolicyText": text,
	}

	// The repository is known to exist here, so echo its registryId (real ECR
	// always returns it).
	if repo, repoErr := h.registry.GetRepository(r.Context(), repositoryName); repoErr == nil {
		resp["registryId"] = repo.RegistryID
	}

	wire.WriteJSON(w, resp)
}

func parseLifecyclePolicyText(text string) (crdriver.LifecyclePolicy, error) {
	var doc lifecyclePolicyText
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return crdriver.LifecyclePolicy{}, err
	}

	rules := make([]crdriver.LifecycleRule, 0, len(doc.Rules))

	for i := range doc.Rules {
		src := &doc.Rules[i]
		rules = append(rules, crdriver.LifecycleRule{
			Priority:    src.RulePriority,
			Description: src.Description,
			TagStatus:   src.Selection.TagStatus,
			// Preserve every entry of tagPatternList/tagPrefixList (real ECR
			// matches on ANY of them); collapsing to the first entry here would
			// silently drop the rest during EvaluateLifecyclePolicy and
			// StartLifecyclePolicyPreview, even though GetLifecyclePolicy still
			// echoes the full raw document.
			TagPatternList: append([]string(nil), src.Selection.TagPatternList...),
			TagPrefixList:  append([]string(nil), src.Selection.TagPrefixList...),
			CountType:      src.Selection.CountType,
			CountValue:     src.Selection.CountNumber,
			Action:         src.Action.Type,
		})
	}

	// Preserve the original document verbatim so GetLifecyclePolicy round-trips it
	// byte-faithfully (Terraform sees no drift), while the structured Rules remain
	// available for lifecycle evaluation.
	return crdriver.LifecyclePolicy{Rules: rules, Document: text}, nil
}

func marshalLifecyclePolicyText(policy *crdriver.LifecyclePolicy) (string, error) {
	// Return the stored document verbatim when available, so a multi-rule policy
	// with full tagPrefixList/tagPatternList arrays comes back exactly as it went
	// in. Fall back to re-serializing the structured rules for policies stored
	// without a raw document.
	if policy.Document != "" {
		return policy.Document, nil
	}

	doc := lifecyclePolicyText{Rules: make([]lifecycleRuleText, 0, len(policy.Rules))}

	for i := range policy.Rules {
		rule := &policy.Rules[i]
		sel := lifecycleSelection{
			TagStatus:   rule.TagStatus,
			CountType:   rule.CountType,
			CountNumber: rule.CountValue,
		}

		sel.TagPatternList = append([]string(nil), rule.TagPatternList...)
		sel.TagPrefixList = append([]string(nil), rule.TagPrefixList...)

		if len(sel.TagPatternList) == 0 && len(sel.TagPrefixList) == 0 && rule.TagPattern != "" {
			sel.TagPatternList = []string{rule.TagPattern}
		}

		doc.Rules = append(doc.Rules, lifecycleRuleText{
			RulePriority: rule.Priority,
			Description:  rule.Description,
			Selection:    sel,
			Action:       lifecycleAction{Type: rule.Action},
		})
	}

	out, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}

	return string(out), nil
}
