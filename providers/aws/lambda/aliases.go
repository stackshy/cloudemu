package lambda

import (
	"context"
	"maps"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// CreateAlias creates a new alias pointing to a specific function version.
func (m *Mock) CreateAlias(ctx context.Context, cfg driver.AliasConfig) (*driver.Alias, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	fd, ok := m.funcs.Get(cfg.FunctionName)
	if !ok {
		return nil, m.errFunctionNotFound(ctx, cfg.FunctionName, "")
	}

	if fd.aliases.Has(cfg.Name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "alias %s already exists", cfg.Name)
	}

	if !m.versionExists(&fd, cfg.FunctionVersion) {
		return nil, m.errFunctionNotFound(ctx, cfg.FunctionName, cfg.FunctionVersion)
	}

	if err := m.validateRoutingConfig(ctx, &fd, cfg.FunctionVersion, cfg.RoutingConfig); err != nil {
		return nil, err
	}

	aliasARN := idgen.AWSARN(
		"lambda", arnRegion(fd.info.ARN, m.opts.Region), m.opts.AccountID,
		"function:"+cfg.FunctionName+":"+cfg.Name,
	)

	a := driver.Alias{
		FunctionName:    cfg.FunctionName,
		Name:            cfg.Name,
		FunctionVersion: cfg.FunctionVersion,
		Description:     cfg.Description,
		RoutingConfig:   copyRoutingConfig(cfg.RoutingConfig),
		AliasARN:        aliasARN,
		CreatedAt:       m.opts.Clock.Now().UTC().Format(time.RFC3339),
		RevisionID:      newRevisionID(),
	}

	fd.aliases.Set(cfg.Name, &aliasData{alias: a})

	result := a

	return &result, nil
}

// UpdateAlias updates an existing alias configuration.
func (m *Mock) UpdateAlias(ctx context.Context, cfg driver.AliasConfig) (*driver.Alias, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	fd, ok := m.funcs.Get(cfg.FunctionName)
	if !ok {
		return nil, m.errFunctionNotFound(ctx, cfg.FunctionName, "")
	}

	ad, ok := fd.aliases.Get(cfg.Name)
	if !ok {
		// Real Lambda's UpdateAlias text names the alias-qualified function ARN.
		return nil, cerrors.Newf(cerrors.NotFound, "Alias not found: %s:%s", fd.info.ARN, cfg.Name)
	}

	// ad is a shared pointer held in the store; guard the read-validate-mutate of
	// its alias fields so a concurrent Update/Get/List cannot race it.
	ad.mu.Lock()
	defer ad.mu.Unlock()

	// Compute the prospective effective FunctionVersion without touching the
	// live alias yet. UpdateAlias is atomic in real AWS: if any validation
	// fails the alias must be left completely unchanged.
	effectiveVersion := ad.alias.FunctionVersion

	if cfg.FunctionVersion != "" {
		if !m.versionExists(&fd, cfg.FunctionVersion) {
			return nil, m.errFunctionNotFound(ctx, cfg.FunctionName, cfg.FunctionVersion)
		}

		effectiveVersion = cfg.FunctionVersion
	}

	if cfg.RoutingConfig != nil {
		// Validate the routing config against the prospective FunctionVersion,
		// which is the effective primary target for this alias.
		if err := m.validateRoutingConfig(ctx, &fd, effectiveVersion, cfg.RoutingConfig); err != nil {
			return nil, err
		}
	}

	// All validation passed: commit the changes to the live alias.
	ad.alias.FunctionVersion = effectiveVersion

	if cfg.Description != "" {
		ad.alias.Description = cfg.Description
	}

	if cfg.RoutingConfig != nil {
		ad.alias.RoutingConfig = copyRoutingConfig(cfg.RoutingConfig)
	}

	ad.alias.RevisionID = newRevisionID()

	// ad is the shared pointer already held in the store, so the in-place
	// mutations above are already visible: no re-Set needed.
	result := ad.alias

	return &result, nil
}

// DeleteAlias removes an alias from a function together with the state scoped
// to the alias qualifier: its resource-based policy, function URL config,
// provisioned concurrency config and event invoke config. Real Lambda keeps
// these as sub-resources of the alias ARN, so a later alias with the same name
// starts with none of them instead of inheriting the old grants.
//
// Deleting an alias the function does not have succeeds without changing
// anything, as real Lambda does (HTTP 204; ResourceNotFoundException is not in
// the DeleteAlias error list). A missing function is still
// ResourceNotFoundException.
func (m *Mock) DeleteAlias(ctx context.Context, functionName, aliasName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	fd, ok := m.funcs.Get(functionName)
	if !ok {
		return m.errFunctionNotFound(ctx, functionName, "")
	}

	if !fd.aliases.Has(aliasName) {
		return nil
	}

	fd.aliases.Delete(aliasName)
	dropQualifierState(&fd, aliasName)
	m.funcs.Set(functionName, fd)

	return nil
}

// dropQualifierState removes everything keyed by a version or alias qualifier:
// the resource-based policy, function URL config, event invoke config and
// provisioned concurrency config. The maps are replaced rather than edited so a
// reader holding an earlier funcData copy is unaffected. Callers hold m.mu.
func dropQualifierState(fd *funcData, qualifier string) {
	fd.policies = withoutKey(fd.policies, qualifier)
	fd.urlConfigs = withoutKey(fd.urlConfigs, qualifier)
	fd.eventInvokeConfigs = withoutKey(fd.eventInvokeConfigs, qualifier)
	fd.provisionedConcurrencyConfigs = withoutKey(fd.provisionedConcurrencyConfigs, qualifier)
}

// withoutKey returns src unchanged when key is absent, otherwise a copy of src
// without key.
func withoutKey[V any](src map[string]V, key string) map[string]V {
	if _, ok := src[key]; !ok {
		return src
	}

	next := maps.Clone(src)
	delete(next, key)

	return next
}

// GetAlias retrieves a specific alias for a function.
func (m *Mock) GetAlias(ctx context.Context, functionName, aliasName string) (*driver.Alias, error) {
	fd, ok := m.funcs.Get(functionName)
	if !ok {
		return nil, m.errFunctionNotFound(ctx, functionName, "")
	}

	ad, ok := fd.aliases.Get(aliasName)
	if !ok {
		// Real Lambda's GetAlias text names the alias-qualified function ARN.
		return nil, cerrors.Newf(cerrors.NotFound, "Cannot find alias arn: %s:%s", fd.info.ARN, aliasName)
	}

	ad.mu.Lock()
	result := ad.alias
	ad.mu.Unlock()

	return &result, nil
}

// ListAliases returns all aliases for a function.
func (m *Mock) ListAliases(ctx context.Context, functionName string) ([]driver.Alias, error) {
	fd, ok := m.funcs.Get(functionName)
	if !ok {
		return nil, m.errFunctionNotFound(ctx, functionName, "")
	}

	all := fd.aliases.All()
	aliases := make([]driver.Alias, 0, len(all))

	for _, ad := range all {
		ad.mu.Lock()
		aliases = append(aliases, ad.alias)
		ad.mu.Unlock()
	}

	return aliases, nil
}

func copyRoutingConfig(rc *driver.AliasRoutingConfig) *driver.AliasRoutingConfig {
	if rc == nil {
		return nil
	}

	if len(rc.AdditionalVersionWeights) == 0 {
		return &driver.AliasRoutingConfig{}
	}

	weights := make(map[string]float64, len(rc.AdditionalVersionWeights))
	for v, w := range rc.AdditionalVersionWeights {
		weights[v] = w
	}

	return &driver.AliasRoutingConfig{AdditionalVersionWeights: weights}
}

// validateRoutingConfig enforces the RoutingConfig.AdditionalVersionWeights
// rules real Lambda applies: neither the alias's own version nor any additional
// version can be $LATEST (InvalidParameterValueException), every additional
// version must exist (ResourceNotFoundException), each weight must be within
// [0.0, 1.0], and the additional weights must sum to at most 1.0
// (InvalidParameterValueException). effectiveVersion is the alias's own
// FunctionVersion after the operation. An empty weights map is a no-op.
func (m *Mock) validateRoutingConfig(
	ctx context.Context, fd *funcData, effectiveVersion string, rc *driver.AliasRoutingConfig,
) error {
	if rc == nil || len(rc.AdditionalVersionWeights) == 0 {
		return nil
	}

	// A weighted alias cannot point to $LATEST. This restriction applies to the
	// alias's own FunctionVersion (the primary target) as well as every
	// additional version. All must be published.
	if effectiveVersion == latestVersion {
		return cerrors.New(cerrors.InvalidArgument,
			"Alias with weights can not be created with function version $LATEST")
	}

	var weightSum float64

	for version, weight := range rc.AdditionalVersionWeights {
		if version == latestVersion {
			return cerrors.New(cerrors.InvalidArgument,
				"Alias with weights can not be created with function version $LATEST")
		}

		if !m.versionExists(fd, version) {
			return m.errFunctionNotFound(ctx, fd.info.Name, version)
		}

		if weight < driver.MinVersionWeight || weight > driver.MaxVersionWeight {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Weight for version %s must be between 0.0 and 1.0", version)
		}

		weightSum += weight
	}

	// The additional weights share traffic with the primary version, so their
	// sum cannot exceed 1.0 (the primary keeps the remainder).
	if weightSum > driver.MaxVersionWeight {
		return cerrors.New(cerrors.InvalidArgument,
			"Sum of the additional version weights must not exceed 1.0")
	}

	return nil
}

// versionExists checks whether a version string exists for the given function.
func (*Mock) versionExists(fd *funcData, version string) bool {
	if version == latestVersion {
		return true
	}

	for _, v := range fd.versions {
		if v.version == version {
			return true
		}
	}

	return false
}
