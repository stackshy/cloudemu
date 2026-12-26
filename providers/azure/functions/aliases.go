package functions

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// CreateAlias creates a new deployment slot alias pointing to a specific function version.
func (m *Mock) CreateAlias(_ context.Context, cfg driver.AliasConfig) (*driver.Alias, error) {
	fd, ok := m.funcs.Get(cfg.FunctionName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", cfg.FunctionName)
	}

	if fd.aliases.Has(cfg.Name) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "alias %s already exists", cfg.Name)
	}

	if !m.versionExists(&fd, cfg.FunctionVersion) {
		return nil, cerrors.Newf(cerrors.NotFound, "version %s not found", cfg.FunctionVersion)
	}

	aliasARN := idgen.AzureID(
		m.opts.AccountID, "cloudemu-rg", "Microsoft.Web",
		"sites", cfg.FunctionName+"/slots/"+cfg.Name,
	)

	a := driver.Alias{
		FunctionName:    cfg.FunctionName,
		Name:            cfg.Name,
		FunctionVersion: cfg.FunctionVersion,
		Description:     cfg.Description,
		RoutingConfig:   copyRoutingConfig(cfg.RoutingConfig),
		AliasARN:        aliasARN,
		CreatedAt:       m.opts.Clock.Now().UTC().Format(time.RFC3339),
	}

	fd.aliases.Set(cfg.Name, &aliasData{alias: a})

	result := a

	return &result, nil
}

// UpdateAlias updates an existing deployment slot alias.
func (m *Mock) UpdateAlias(_ context.Context, cfg driver.AliasConfig) (*driver.Alias, error) {
	fd, ok := m.funcs.Get(cfg.FunctionName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", cfg.FunctionName)
	}

	var result driver.Alias

	found, err := fd.aliases.Mutate(cfg.Name, func(p **aliasData) error {
		alias := &(*p).alias

		if cfg.FunctionVersion != "" {
			if !m.versionExists(&fd, cfg.FunctionVersion) {
				return cerrors.Newf(cerrors.NotFound, "version %s not found", cfg.FunctionVersion)
			}

			alias.FunctionVersion = cfg.FunctionVersion
		}

		if cfg.Description != "" {
			alias.Description = cfg.Description
		}

		if cfg.RoutingConfig != nil {
			alias.RoutingConfig = copyRoutingConfig(cfg.RoutingConfig)
		}

		result = (*p).Clone().alias

		return nil
	})
	if !found {
		return nil, cerrors.Newf(cerrors.NotFound, "alias %s not found", cfg.Name)
	}

	if err != nil {
		return nil, err
	}

	return &result, nil
}

// DeleteAlias removes a deployment slot alias from a function.
func (m *Mock) DeleteAlias(_ context.Context, functionName, aliasName string) error {
	fd, ok := m.funcs.Get(functionName)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "function %s not found", functionName)
	}

	if !fd.aliases.Has(aliasName) {
		return cerrors.Newf(cerrors.NotFound, "alias %s not found", aliasName)
	}

	fd.aliases.Delete(aliasName)

	return nil
}

// GetAlias retrieves a specific deployment slot alias for a function.
func (m *Mock) GetAlias(_ context.Context, functionName, aliasName string) (*driver.Alias, error) {
	fd, ok := m.funcs.Get(functionName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", functionName)
	}

	ad, ok := fd.aliases.Get(aliasName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "alias %s not found", aliasName)
	}

	result := ad.alias

	return &result, nil
}

// ListAliases returns all deployment slot aliases for a function.
func (m *Mock) ListAliases(_ context.Context, functionName string) ([]driver.Alias, error) {
	fd, ok := m.funcs.Get(functionName)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", functionName)
	}

	all := fd.aliases.All()
	aliases := make([]driver.Alias, 0, len(all))

	for _, ad := range all {
		aliases = append(aliases, ad.alias)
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
