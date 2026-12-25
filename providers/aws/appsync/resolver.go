package appsync

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/gqlschema"
	"github.com/stackshy/cloudemu/v2/services/appsync/driver"
)

const (
	maxBatchSizeLimit = 2000
	jsonNull          = "null"
	minCacheTTL       = 1
	maxCacheTTL       = 3600
)

func resolverKey(typeName, fieldName string) string { return typeName + "." + fieldName }

func (m *Mock) resolverARN(apiID, typeName, fieldName string) string {
	return m.typeARN(apiID, typeName) + "/resolvers/" + fieldName
}

// CreateResolver attaches a resolver to an existing field of an existing type.
func (m *Mock) CreateResolver(_ context.Context, in *driver.ResolverInput) (*driver.Resolver, error) {
	ad, err := m.getAPI(in.APIID)
	if err != nil {
		return nil, err
	}

	var result *driver.Resolver

	err = m.editAPI(ad, func(ad *apiData) error {
		if cerr := checkResolver(ad, in); cerr != nil {
			return cerr
		}

		key := resolverKey(in.TypeName, in.FieldName)
		if _, exists := ad.resolvers[key]; exists {
			return badRequest("a resolver for %s already exists", key)
		}

		r := m.newResolver(in)
		ad.resolvers[key] = r
		out := copyResolver(&r)

		result = &out

		return nil
	})

	return result, err
}

// GetResolver returns one resolver.
func (m *Mock) GetResolver(_ context.Context, apiID, typeName, fieldName string) (*driver.Resolver, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	r, ok := ad.resolvers[resolverKey(typeName, fieldName)]
	if !ok {
		return nil, notFound("Resolver for %s.%s not found", typeName, fieldName)
	}

	out := copyResolver(&r)

	return &out, nil
}

// UpdateResolver replaces a resolver's configuration, keeping its ARN.
func (m *Mock) UpdateResolver(_ context.Context, in *driver.ResolverInput) (*driver.Resolver, error) {
	ad, err := m.getAPI(in.APIID)
	if err != nil {
		return nil, err
	}

	var result *driver.Resolver

	err = m.editAPI(ad, func(ad *apiData) error {
		key := resolverKey(in.TypeName, in.FieldName)
		if _, ok := ad.resolvers[key]; !ok {
			return notFound("Resolver for %s not found", key)
		}

		if cerr := checkResolver(ad, in); cerr != nil {
			return cerr
		}

		r := m.newResolver(in)
		ad.resolvers[key] = r
		out := copyResolver(&r)

		result = &out

		return nil
	})

	return result, err
}

// DeleteResolver removes a resolver.
func (m *Mock) DeleteResolver(_ context.Context, apiID, typeName, fieldName string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		key := resolverKey(typeName, fieldName)
		if _, ok := ad.resolvers[key]; !ok {
			return notFound("Resolver for %s not found", key)
		}

		delete(ad.resolvers, key)

		return nil
	})
}

// ListResolvers returns a page of the resolvers on one type, ordered by field.
func (m *Mock) ListResolvers(_ context.Context, apiID, typeName string, page driver.Page) ([]driver.Resolver, string, error) {
	if err := validatePage(page); err != nil {
		return nil, "", err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, "", err
	}

	if _, _, err = ad.lookupType(typeName); err != nil {
		return nil, "", err
	}

	return pageResolvers(ad, page, func(r *driver.Resolver) bool { return r.TypeName == typeName })
}

// ListResolversByFunction returns a page of the pipeline resolvers that run a
// function.
func (m *Mock) ListResolversByFunction(_ context.Context, apiID, functionID string, page driver.Page) ([]driver.Resolver, string, error) {
	if err := validatePage(page); err != nil {
		return nil, "", err
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, "", err
	}

	if _, ok := ad.functions[functionID]; !ok {
		return nil, "", notFound("Function %s not found", functionID)
	}

	return pageResolvers(ad, page, func(r *driver.Resolver) bool { return usesFunction(r, functionID) })
}

func pageResolvers(ad *apiData, page driver.Page, match func(*driver.Resolver) bool) ([]driver.Resolver, string, error) {
	keys := make([]string, 0, len(ad.resolvers))

	for k := range ad.resolvers {
		r := ad.resolvers[k]
		if match(&r) {
			keys = append(keys, k)
		}
	}

	sort.Strings(keys)

	start, end, next := paginate(len(keys), page)
	out := make([]driver.Resolver, 0, end-start)

	for _, k := range keys[start:end] {
		r := ad.resolvers[k]
		out = append(out, copyResolver(&r))
	}

	return out, next, nil
}

func (m *Mock) newResolver(in *driver.ResolverInput) driver.Resolver {
	kind := in.Kind
	if kind == "" {
		kind = driver.ResolverUnit
	}

	return driver.Resolver{
		APIID: in.APIID, TypeName: in.TypeName, FieldName: in.FieldName,
		ResolverArn:             m.resolverARN(in.APIID, in.TypeName, in.FieldName),
		Kind:                    kind,
		DataSourceName:          in.DataSourceName,
		RequestMappingTemplate:  in.RequestMappingTemplate,
		ResponseMappingTemplate: in.ResponseMappingTemplate,
		Code:                    in.Code,
		RuntimeName:             in.RuntimeName,
		RuntimeVersion:          in.RuntimeVersion,
		PipelineFunctions:       append([]string(nil), in.PipelineFunctions...),
		MaxBatchSize:            in.MaxBatchSize,
		Extra:                   copyExtra(in.Extra),
	}
}

func copyResolver(r *driver.Resolver) driver.Resolver {
	out := *r
	out.PipelineFunctions = append([]string(nil), r.PipelineFunctions...)
	out.Extra = copyExtra(r.Extra)

	return out
}

// checkResolver validates a resolver against the API's schema and data
// sources.
func checkResolver(ad *apiData, in *driver.ResolverInput) error {
	if in.TypeName == "" || in.FieldName == "" {
		return badRequest("typeName and fieldName are required")
	}

	if err := checkResolverTarget(ad, in.TypeName, in.FieldName); err != nil {
		return err
	}

	if err := checkResolverShape(ad, in); err != nil {
		return err
	}

	if in.MaxBatchSize < 0 || in.MaxBatchSize > maxBatchSizeLimit {
		return badRequest("maxBatchSize must be between 0 and %d", maxBatchSizeLimit)
	}

	return checkCaching(in.Extra)
}

func checkResolverTarget(ad *apiData, typeName, fieldName string) error {
	_, def, err := ad.lookupType(typeName)
	if err != nil {
		return err
	}

	if def.Kind != gqlschema.KindObject {
		return badRequest("type %q is not an object type; resolvers attach to object type fields", typeName)
	}

	if !def.HasField(fieldName) {
		return badRequest("type %q does not have a field named %q", typeName, fieldName)
	}

	return nil
}

func checkResolverShape(ad *apiData, in *driver.ResolverInput) error {
	switch in.Kind {
	case "", driver.ResolverUnit, driver.ResolverPipeline:
	default:
		return badRequest("1 validation error detected: Value '%s' at 'kind' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [UNIT, PIPELINE]", in.Kind)
	}

	if err := checkRuntime(in); err != nil {
		return err
	}

	if in.Kind == driver.ResolverPipeline {
		if in.DataSourceName != "" {
			return badRequest("a PIPELINE resolver cannot have a data source")
		}

		if len(in.PipelineFunctions) == 0 {
			return badRequest("a PIPELINE resolver must list at least one function in pipelineConfig")
		}

		for _, id := range in.PipelineFunctions {
			if _, ok := ad.functions[id]; !ok {
				return notFound("Function %s not found", id)
			}
		}

		return nil
	}

	if len(in.PipelineFunctions) != 0 {
		return badRequest("pipelineConfig is only valid for a PIPELINE resolver")
	}

	if in.DataSourceName == "" {
		return badRequest("dataSourceName is required for a UNIT resolver")
	}

	if _, ok := ad.dataSrcs[in.DataSourceName]; !ok {
		return notFound("data source %q not found", in.DataSourceName)
	}

	return nil
}

func checkRuntime(in *driver.ResolverInput) error {
	if in.RuntimeName == "" {
		if in.Code != "" {
			return badRequest("code requires a runtime")
		}

		return nil
	}

	if in.RuntimeName != driver.RuntimeAppSyncJS {
		return badRequest("1 validation error detected: Value '%s' at 'runtime.name' failed to satisfy constraint: "+
			"Member must satisfy enum value set: [APPSYNC_JS]", in.RuntimeName)
	}

	if in.RuntimeVersion == "" {
		return badRequest("runtime.runtimeVersion is required")
	}

	if in.Code == "" {
		return badRequest("code is required when a runtime is set")
	}

	if in.RequestMappingTemplate != "" || in.ResponseMappingTemplate != "" {
		return badRequest("mapping templates cannot be combined with a runtime and code")
	}

	return nil
}

func checkCaching(extra map[string]json.RawMessage) error {
	raw, ok := extra["cachingConfig"]
	if !ok || string(raw) == jsonNull {
		return nil
	}

	var cfg struct {
		TTL int64 `json:"ttl"`
	}

	if err := json.Unmarshal(raw, &cfg); err != nil {
		return badRequest("cachingConfig is malformed: %v", err)
	}

	if cfg.TTL < minCacheTTL || cfg.TTL > maxCacheTTL {
		return badRequest("cachingConfig.ttl must be between %d and %d", minCacheTTL, maxCacheTTL)
	}

	return nil
}
