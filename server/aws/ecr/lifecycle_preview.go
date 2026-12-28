package ecr

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// lifecyclePreviewer is the AWS-specific StartLifecyclePolicyPreview/
// GetLifecyclePolicyPreview surface. Azure ACR and GCP Artifact Registry have
// no lifecycle-preview API, so this is not part of the portable
// ContainerRegistry driver; the handler reaches it via type assertion, the
// same pattern used for PutImageTagMutability and PutImageScanningConfiguration.
// The provider owns the preview state and its IN_PROGRESS to COMPLETE settling.
type lifecyclePreviewer interface {
	StartLifecyclePolicyPreview(
		ctx context.Context, repository string, override *crdriver.LifecyclePolicy,
	) (text, status string, err error)
	GetLifecyclePolicyPreview(
		ctx context.Context, repository string,
	) (results []crdriver.LifecyclePreviewResult, text, status string, err error)
}

func (h *Handler) startLifecyclePolicyPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName      string `json:"repositoryName"`
		LifecyclePolicyText string `json:"lifecyclePolicyText"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	previewer, ok := assertMgr[lifecyclePreviewer](h, w, "lifecycle policy preview not supported")
	if !ok {
		return
	}

	var override *crdriver.LifecyclePolicy

	if req.LifecyclePolicyText != "" {
		parsed, err := parseLifecyclePolicyText(req.LifecyclePolicyText)
		if err != nil {
			writeErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
			return
		}

		override = &parsed
	}

	text, status, err := previewer.StartLifecyclePolicyPreview(r.Context(), req.RepositoryName, override)
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := map[string]any{
		keyRepositoryName:     req.RepositoryName,
		"lifecyclePolicyText": text,
		keyStatus:             status,
	}

	if repo, err := h.registry.GetRepository(r.Context(), req.RepositoryName); err == nil {
		resp["registryId"] = repo.RegistryID
	}

	wire.WriteJSON(w, resp)
}

func (h *Handler) getLifecyclePolicyPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RepositoryName string `json:"repositoryName"`
		MaxResults     int    `json:"maxResults"`
		NextToken      string `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	previewer, ok := assertMgr[lifecyclePreviewer](h, w, "lifecycle policy preview not supported")
	if !ok {
		return
	}

	results, text, status, err := previewer.GetLifecyclePolicyPreview(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	repo, err := h.registry.GetRepository(r.Context(), req.RepositoryName)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(results, func(p crdriver.LifecyclePreviewResult) []string {
		return []string{pagination.IntPosition(int64(p.AppliedRulePriority)), p.PushedAt, p.Digest}
	}, pagination.Ascending, req.NextToken, req.MaxResults)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return
	}

	resp := map[string]any{
		keyRepositoryName:     req.RepositoryName,
		keyRegistryID:         repo.RegistryID,
		"lifecyclePolicyText": text,
		keyStatus:             status,
		"previewResults":      toLifecyclePreviewResultsJSON(page.Items),
		"summary":             map[string]any{"expiringImageTotalCount": len(results)},
	}

	if page.NextPageToken != "" {
		resp["nextToken"] = page.NextPageToken
	}

	wire.WriteJSON(w, resp)
}

func toLifecyclePreviewResultsJSON(results []crdriver.LifecyclePreviewResult) []map[string]any {
	out := make([]map[string]any, 0, len(results))

	for _, res := range results {
		out = append(out, map[string]any{
			"imageDigest":         res.Digest,
			keyImageTags:          res.Tags,
			"imagePushedAt":       epochSeconds(res.PushedAt),
			"appliedRulePriority": res.AppliedRulePriority,
			"action":              map[string]any{"type": "EXPIRE"},
		})
	}

	return out
}
