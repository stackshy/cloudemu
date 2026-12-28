package ecr

import (
	"context"
	"net/http"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// creationTemplateManager is the AWS-specific repository creation template
// surface of the ECR provider.
type creationTemplateManager interface {
	CreateRepositoryCreationTemplate(
		ctx context.Context, t *crdriver.RepositoryCreationTemplate,
	) (crdriver.RepositoryCreationTemplate, error)
	DescribeRepositoryCreationTemplates(
		ctx context.Context, prefixes []string,
	) ([]crdriver.RepositoryCreationTemplate, string, error)
	UpdateRepositoryCreationTemplate(
		ctx context.Context, prefix string, upd *crdriver.RepositoryCreationTemplateUpdate,
	) (crdriver.RepositoryCreationTemplate, error)
	DeleteRepositoryCreationTemplate(ctx context.Context, prefix string) (crdriver.RepositoryCreationTemplate, error)
}

type exclusionFilterJSON struct {
	Filter     string `json:"filter"`
	FilterType string `json:"filterType"`
}

// creationTemplateFields are the settings Create and Update share.
type creationTemplateFields struct {
	Prefix                             string                `json:"prefix"`
	Description                        *string               `json:"description"`
	AppliedFor                         []string              `json:"appliedFor"`
	ImageTagMutability                 *string               `json:"imageTagMutability"`
	ImageTagMutabilityExclusionFilters []exclusionFilterJSON `json:"imageTagMutabilityExclusionFilters"`
	EncryptionConfiguration            *encryptionConfigJSON `json:"encryptionConfiguration"`
	ResourceTags                       []tagJSON             `json:"resourceTags"`
	RepositoryPolicy                   *string               `json:"repositoryPolicy"`
	LifecyclePolicy                    *string               `json:"lifecyclePolicy"`
	CustomRoleARN                      *string               `json:"customRoleArn"`
}

type creationTemplateJSON struct {
	Prefix                             string                `json:"prefix"`
	Description                        string                `json:"description,omitempty"`
	AppliedFor                         []string              `json:"appliedFor"`
	ImageTagMutability                 string                `json:"imageTagMutability,omitempty"`
	ImageTagMutabilityExclusionFilters []exclusionFilterJSON `json:"imageTagMutabilityExclusionFilters,omitempty"`
	EncryptionConfiguration            *encryptionConfigJSON `json:"encryptionConfiguration,omitempty"`
	ResourceTags                       []tagJSON             `json:"resourceTags,omitempty"`
	RepositoryPolicy                   string                `json:"repositoryPolicy,omitempty"`
	LifecyclePolicy                    string                `json:"lifecyclePolicy,omitempty"`
	CustomRoleARN                      string                `json:"customRoleArn,omitempty"`
	CreatedAt                          float64               `json:"createdAt,omitempty"`
	UpdatedAt                          float64               `json:"updatedAt,omitempty"`
}

func toCreationTemplateJSON(t *crdriver.RepositoryCreationTemplate) creationTemplateJSON {
	out := creationTemplateJSON{
		Prefix: t.Prefix, Description: t.Description, AppliedFor: t.AppliedFor,
		ImageTagMutability: t.ImageTagMutability, RepositoryPolicy: t.RepositoryPolicy,
		LifecyclePolicy: t.LifecyclePolicy, CustomRoleARN: t.CustomRoleARN,
		CreatedAt: epochSeconds(t.CreatedAt), UpdatedAt: epochSeconds(t.UpdatedAt),
	}

	for _, f := range t.ImageTagMutabilityExclusionFilters {
		out.ImageTagMutabilityExclusionFilters = append(out.ImageTagMutabilityExclusionFilters,
			exclusionFilterJSON{Filter: f.Filter, FilterType: f.FilterType})
	}

	if t.Encryption != nil {
		out.EncryptionConfiguration = &encryptionConfigJSON{EncryptionType: t.Encryption.Type, KmsKey: t.Encryption.KmsKey}
	}

	out.ResourceTags = tagsFromMap(t.ResourceTags)

	return out
}

func tagsFromMap(m map[string]string) []tagJSON {
	if len(m) == 0 {
		return nil
	}

	out := make([]tagJSON, 0, len(m))
	for k, v := range m {
		out = append(out, tagJSON{Key: k, Value: v})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })

	return out
}

func (f *creationTemplateFields) filters() []crdriver.TagMutabilityExclusionFilter {
	if f.ImageTagMutabilityExclusionFilters == nil {
		return nil
	}

	out := make([]crdriver.TagMutabilityExclusionFilter, 0, len(f.ImageTagMutabilityExclusionFilters))
	for _, x := range f.ImageTagMutabilityExclusionFilters {
		out = append(out, crdriver.TagMutabilityExclusionFilter{Filter: x.Filter, FilterType: x.FilterType})
	}

	return out
}

func (f *creationTemplateFields) encryption() *crdriver.EncryptionConfig {
	if f.EncryptionConfiguration == nil {
		return nil
	}

	return &crdriver.EncryptionConfig{Type: f.EncryptionConfiguration.EncryptionType, KmsKey: f.EncryptionConfiguration.KmsKey}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

func (h *Handler) routeCreationTemplates(w http.ResponseWriter, r *http.Request, op string) bool {
	switch op {
	case "CreateRepositoryCreationTemplate":
		h.createCreationTemplate(w, r)
	case "DescribeRepositoryCreationTemplates":
		h.describeCreationTemplates(w, r)
	case "UpdateRepositoryCreationTemplate":
		h.updateCreationTemplate(w, r)
	case "DeleteRepositoryCreationTemplate":
		h.deleteCreationTemplate(w, r)
	default:
		return false
	}

	return true
}

func (h *Handler) createCreationTemplate(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[creationTemplateManager](h, w, "repository creation templates not supported")
	if !ok {
		return
	}

	var req creationTemplateFields
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	t, err := mgr.CreateRepositoryCreationTemplate(r.Context(), &crdriver.RepositoryCreationTemplate{
		Prefix: req.Prefix, Description: deref(req.Description), AppliedFor: req.AppliedFor,
		ImageTagMutability:                 deref(req.ImageTagMutability),
		ImageTagMutabilityExclusionFilters: req.filters(),
		Encryption:                         req.encryption(),
		ResourceTags:                       tagsToMap(req.ResourceTags),
		RepositoryPolicy:                   deref(req.RepositoryPolicy),
		LifecyclePolicy:                    deref(req.LifecyclePolicy),
		CustomRoleARN:                      deref(req.CustomRoleARN),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyRegistryID: h.accountID(r), keyTemplate: toCreationTemplateJSON(&t)})
}

func (h *Handler) describeCreationTemplates(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[creationTemplateManager](h, w, "repository creation templates not supported")
	if !ok {
		return
	}

	var req struct {
		Prefixes   []string `json:"prefixes"`
		MaxResults int      `json:"maxResults"`
		NextToken  string   `json:"nextToken"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if !validTemplateMaxResults(req.MaxResults) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "maxResults must be between 1 and 1000"))
		return
	}

	all, registryID, err := mgr.DescribeRepositoryCreationTemplates(r.Context(), req.Prefixes)
	if err != nil {
		writeErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(all,
		func(t crdriver.RepositoryCreationTemplate) []string { return []string{t.Prefix} }, pagination.Ascending,
		req.NextToken, req.MaxResults)
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, err.Error()))
		return
	}

	out := make([]creationTemplateJSON, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, toCreationTemplateJSON(&page.Items[i]))
	}

	resp := map[string]any{keyRegistryID: registryID, "repositoryCreationTemplates": out}
	if page.NextPageToken != "" {
		resp["nextToken"] = page.NextPageToken
	}

	wire.WriteJSON(w, resp)
}

// validTemplateMaxResults accepts an omitted maxResults (the default page) or one
// within the documented 1-1000 range.
func validTemplateMaxResults(n int) bool { return n == 0 || (n >= 1 && n <= maxTemplateResults) }

func (h *Handler) updateCreationTemplate(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[creationTemplateManager](h, w, "repository creation templates not supported")
	if !ok {
		return
	}

	var req creationTemplateFields
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	upd := &crdriver.RepositoryCreationTemplateUpdate{
		Description: req.Description, AppliedFor: req.AppliedFor, ImageTagMutability: req.ImageTagMutability,
		ImageTagMutabilityExclusionFilters: req.filters(), Encryption: req.encryption(),
		RepositoryPolicy: req.RepositoryPolicy, LifecyclePolicy: req.LifecyclePolicy, CustomRoleARN: req.CustomRoleARN,
	}

	if req.ResourceTags != nil {
		upd.ResourceTags = tagsToMap(req.ResourceTags)
	}

	t, err := mgr.UpdateRepositoryCreationTemplate(r.Context(), req.Prefix, upd)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyRegistryID: h.accountID(r), keyTemplate: toCreationTemplateJSON(&t)})
}

func (h *Handler) deleteCreationTemplate(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[creationTemplateManager](h, w, "repository creation templates not supported")
	if !ok {
		return
	}

	var req struct {
		Prefix string `json:"prefix"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	t, err := mgr.DeleteRepositoryCreationTemplate(r.Context(), req.Prefix)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteJSON(w, map[string]any{keyRegistryID: h.accountID(r), keyTemplate: toCreationTemplateJSON(&t)})
}

const maxTemplateResults = 1000
