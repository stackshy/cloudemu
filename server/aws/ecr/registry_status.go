package ecr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// registryStatusManager is the AWS-specific read-only status surface:
// replication status, batched scanning configuration and pull-through rule
// validation.
type registryStatusManager interface {
	DescribeImageReplicationStatus(
		ctx context.Context, repository, reference string,
	) (statuses []crdriver.ImageReplicationStatus, digest string, err error)
	BatchGetRepositoryScanningConfiguration(
		ctx context.Context, names []string,
	) ([]crdriver.RepositoryScanningConfiguration, []crdriver.RepositoryScanningConfigurationFailure, error)
	ValidatePullThroughCacheRule(ctx context.Context, prefix string) (crdriver.PullThroughCacheRuleValidation, error)
}

func (h *Handler) routeRegistryStatus(w http.ResponseWriter, r *http.Request, op string) bool {
	switch op {
	case "DescribeImageReplicationStatus":
		h.describeImageReplicationStatus(w, r)
	case "BatchGetRepositoryScanningConfiguration":
		h.batchGetRepositoryScanningConfiguration(w, r)
	case "ValidatePullThroughCacheRule":
		h.validatePullThroughCacheRule(w, r)
	default:
		return false
	}

	return true
}

func (h *Handler) describeImageReplicationStatus(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[registryStatusManager](h, w, "image replication status not supported")
	if !ok {
		return
	}

	var req imageScanRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	statuses, _, err := mgr.DescribeImageReplicationStatus(r.Context(), req.RepositoryName, req.ImageID.reference())
	if err != nil {
		writeErr(w, err)
		return
	}

	out := make([]map[string]any, 0, len(statuses))

	for _, s := range statuses {
		item := map[string]any{"region": s.Region, keyRegistryID: s.RegistryID, keyStatus: s.Status}
		if s.FailureCode != "" {
			item["failureCode"] = s.FailureCode
		}

		out = append(out, item)
	}

	wire.WriteJSON(w, map[string]any{
		keyRepositoryName: req.RepositoryName, keyImageID: req.ImageID.response(), "replicationStatuses": out,
	})
}

func (h *Handler) batchGetRepositoryScanningConfiguration(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[registryStatusManager](h, w, "repository scanning configuration not supported")
	if !ok {
		return
	}

	var req struct {
		RepositoryNames []string `json:"repositoryNames"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	configs, failures, err := mgr.BatchGetRepositoryScanningConfiguration(r.Context(), req.RepositoryNames)
	if err != nil {
		writeErr(w, err)
		return
	}

	cfgOut := make([]map[string]any, 0, len(configs))

	for i := range configs {
		c := &configs[i]
		filters := make([]scanningFilterJSON, 0, len(c.AppliedScanFilters))

		for _, f := range c.AppliedScanFilters {
			filters = append(filters, scanningFilterJSON{Filter: f.Filter, FilterType: f.FilterType})
		}

		cfgOut = append(cfgOut, map[string]any{
			"repositoryArn": c.RepositoryARN, keyRepositoryName: c.RepositoryName, "scanOnPush": c.ScanOnPush,
			"scanFrequency": c.ScanFrequency, "appliedScanFilters": filters,
		})
	}

	failOut := make([]map[string]any, 0, len(failures))
	for _, f := range failures {
		failOut = append(failOut, map[string]any{
			keyRepositoryName: f.RepositoryName, keyFailureCode: f.FailureCode, keyFailureReason: f.FailureReason,
		})
	}

	wire.WriteJSON(w, map[string]any{"scanningConfigurations": cfgOut, keyFailures: failOut})
}

func (h *Handler) validatePullThroughCacheRule(w http.ResponseWriter, r *http.Request) {
	mgr, ok := assertMgr[registryStatusManager](h, w, "pull through cache rule validation not supported")
	if !ok {
		return
	}

	var req struct {
		ECRRepositoryPrefix string `json:"ecrRepositoryPrefix"`
	}

	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	res, err := mgr.ValidatePullThroughCacheRule(r.Context(), req.ECRRepositoryPrefix)
	if err != nil {
		writeErr(w, err)
		return
	}

	rule := &res.Rule
	resp := map[string]any{
		"ecrRepositoryPrefix": rule.ECRRepositoryPrefix, keyRegistryID: rule.RegistryID, "isValid": res.IsValid,
	}

	for k, v := range map[string]string{
		"upstreamRegistryUrl": rule.UpstreamRegistryURL, "upstreamRepositoryPrefix": rule.UpstreamRepositoryPrefix,
		"credentialArn": rule.CredentialARN, "customRoleArn": rule.CustomRoleARN, "failure": res.Failure,
	} {
		if v != "" {
			resp[k] = v
		}
	}

	wire.WriteJSON(w, resp)
}
