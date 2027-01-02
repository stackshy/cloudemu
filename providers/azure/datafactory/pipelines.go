package datafactory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

// Compile-time check that Mock implements Pipelines.
var _ driver.Pipelines = (*Mock)(nil)

const (
	pipelinesType     = "pipelines"
	pipelinesFullType = providerNamespace + "/" + factoriesType + "/" + pipelinesType

	datasetRefType  = "DatasetReference"
	pipelineRefType = "PipelineReference"
)

// resourceRef names another child of the same factory.
type resourceRef struct {
	kind string // the ARM reference type, such as DatasetReference
	name string
}

func pipelineKey(sub, rg, factoryName, name string) string {
	return key(sub, rg, factoryName) + "/" + strings.ToLower(name)
}

func (m *Mock) nextPipelineETagSeq() uint64 {
	var seq uint64

	_ = m.pipelineETagSeq.Mutate(func(v *uint64) error {
		*v++
		seq = *v

		return nil
	})

	return seq
}

func nextPipelineETag(k, prevETag string, seq uint64) string {
	return `"` + idgen.SyntheticGUID(fmt.Sprintf("datafactory/pipeline/etag/%s/%d/%s", k, seq, prevETag)) + `"`
}

// jsonView returns props as plain decoded JSON, so that typed maps and slices
// from Go callers are inspected like a request body.
func jsonView(props map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(props)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "properties are not valid JSON: %v", err)
	}

	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "properties are not valid JSON: %v", err)
	}

	return out, nil
}

// validatePipelineConfig returns the properties as decoded JSON, which is what
// gets stored, and the resources they reference.
func validatePipelineConfig(cfg *driver.PipelineConfig) (map[string]any, []resourceRef, error) {
	if cfg.ResourceGroup == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "resource group is required")
	}

	if cfg.FactoryName == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "factory name is required")
	}

	if err := validateChildResourceName("pipeline", cfg.Name); err != nil {
		return nil, nil, err
	}

	if cfg.Properties == nil {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "pipeline properties are required")
	}

	props, err := jsonView(cfg.Properties)
	if err != nil {
		return nil, nil, err
	}

	// Only top-level names are checked for uniqueness.
	if err := validateActivities(props["activities"], map[string]bool{}); err != nil {
		return nil, nil, err
	}

	return props, collectRefs(props, nil), nil
}

// validateActivities checks that each activity, nested ones included, has a
// name and a type. A non-nil seen also requires the names of this list to be
// unique.
func validateActivities(raw any, seen map[string]bool) error {
	if raw == nil {
		return nil
	}

	activities, ok := raw.([]any)
	if !ok {
		return cerrors.New(cerrors.InvalidArgument, "pipeline activities must be an array")
	}

	for _, a := range activities {
		activity, ok := a.(map[string]any)
		if !ok {
			return cerrors.New(cerrors.InvalidArgument, "each pipeline activity must be an object")
		}

		name, _ := activity["name"].(string)
		typ, _ := activity["type"].(string)

		if strings.TrimSpace(name) == "" || strings.TrimSpace(typ) == "" {
			return cerrors.New(cerrors.InvalidArgument, "each pipeline activity needs a name and a type")
		}

		if seen != nil {
			if seen[strings.ToLower(name)] {
				return cerrors.Newf(cerrors.InvalidArgument, "duplicate pipeline activity name %q", name)
			}

			seen[strings.ToLower(name)] = true
		}

		if err := validateNestedActivities(activity["typeProperties"]); err != nil {
			return err
		}
	}

	return nil
}

// validateNestedActivities checks the activity lists of a control activity:
// ForEach, Until, IfCondition and Switch.
func validateNestedActivities(raw any) error {
	typeProps, _ := raw.(map[string]any)

	for _, field := range []string{"activities", "ifTrueActivities", "ifFalseActivities", "defaultActivities"} {
		if err := validateActivities(typeProps[field], nil); err != nil {
			return err
		}
	}

	cases, _ := typeProps["cases"].([]any)
	for _, c := range cases {
		branch, _ := c.(map[string]any)
		if err := validateActivities(branch["activities"], nil); err != nil {
			return err
		}
	}

	return nil
}

// collectRefs finds every dataset, linked service and pipeline reference in v,
// at any depth. A referenceName that is an expression is resolved only at run
// time, so it is left out.
func collectRefs(v any, refs []resourceRef) []resourceRef {
	switch t := v.(type) {
	case map[string]any:
		kind, _ := t["type"].(string)
		name, _ := t["referenceName"].(string)

		isRef := kind == datasetRefType || kind == linkedServiceRefType || kind == pipelineRefType
		if isRef && name != "" && !strings.HasPrefix(name, "@") {
			refs = append(refs, resourceRef{kind: kind, name: name})
		}

		for _, child := range t {
			refs = collectRefs(child, refs)
		}
	case []any:
		for _, child := range t {
			refs = collectRefs(child, refs)
		}
	}

	return refs
}

// checkRefsLocked rejects a pipeline that names a resource the factory lacks.
// A pipeline may name itself.
func (m *Mock) checkRefsLocked(sub, rg, factoryName, self string, refs []resourceRef) error {
	for _, ref := range refs {
		var found bool

		switch ref.kind {
		case datasetRefType:
			_, found = m.datasets.Get(datasetKey(sub, rg, factoryName, ref.name))
		case linkedServiceRefType:
			_, found = m.linkedServices.Get(linkedServiceKey(sub, rg, factoryName, ref.name))
		case pipelineRefType:
			found = strings.EqualFold(ref.name, self)
			if !found {
				_, found = m.pipelines.Get(pipelineKey(sub, rg, factoryName, ref.name))
			}
		}

		if !found {
			return cerrors.Newf(cerrors.InvalidArgument,
				"the document creation or update failed because of invalid reference %q", ref.name)
		}
	}

	return nil
}

// pipelineReferencingLocked returns the name of a pipeline that references the
// resource, or "". A pipeline does not hold itself.
func (m *Mock) pipelineReferencingLocked(sub, resourceGroup, factoryName, kind, name string) string {
	all := m.pipelines.SortedValues()
	for i := range all {
		if !childOf(all[i].Subscription, all[i].ResourceGroup, all[i].FactoryName, sub, resourceGroup, factoryName) {
			continue
		}

		if kind == pipelineRefType && strings.EqualFold(all[i].Name, name) {
			continue
		}

		for _, ref := range collectRefs(all[i].Properties, nil) {
			if ref.kind == kind && strings.EqualFold(ref.name, name) {
				return all[i].Name
			}
		}
	}

	return ""
}

func referencedByPipelineError(pipeline string) error {
	return cerrors.Newf(cerrors.FailedPrecondition,
		"the document cannot be deleted since it is referenced by pipeline %q", pipeline)
}

func clonePipeline(p *driver.Pipeline) *driver.Pipeline {
	out := *p
	out.Properties = cloneAnyMap(p.Properties)

	return &out
}

func cloneMaskedPipeline(p *driver.Pipeline) *driver.Pipeline {
	out := clonePipeline(p)
	maskSecureStrings(out.Properties)

	return out
}

// CreateOrUpdatePipeline creates or replaces a pipeline under an existing factory.
//
//nolint:gocritic // hugeParam: cfg matches the driver interface signature; copied once on entry.
func (m *Mock) CreateOrUpdatePipeline(ctx context.Context, cfg driver.PipelineConfig) (*driver.Pipeline, error) {
	props, refs, err := validatePipelineConfig(&cfg)
	if err != nil {
		return nil, err
	}

	sub := cfg.Subscription
	if sub == "" {
		sub = m.sub(ctx, cfg.ResourceGroup, cfg.FactoryName)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	factory, err := m.requireFactoryLocked(sub, cfg.ResourceGroup, cfg.FactoryName)
	if err != nil {
		return nil, err
	}

	k := pipelineKey(sub, cfg.ResourceGroup, cfg.FactoryName, cfg.Name)
	existing, existed := m.pipelines.Get(k)

	if strings.TrimSpace(cfg.IfMatch) != "" {
		if !existed || !etagMatchesStrong(existing.ETag, cfg.IfMatch) {
			return nil, cerrors.Newf(cerrors.Aborted, "if-match etag %s does not match pipeline %q", cfg.IfMatch, cfg.Name)
		}
	}

	if err := m.checkRefsLocked(sub, cfg.ResourceGroup, cfg.FactoryName, cfg.Name, refs); err != nil {
		return nil, err
	}

	p := driver.Pipeline{
		ID:            factory.ID + "/" + pipelinesType + "/" + cfg.Name,
		Name:          cfg.Name,
		FactoryName:   factory.Name,
		Subscription:  factory.Subscription,
		ResourceGroup: factory.ResourceGroup,
		Properties:    props,
		ETag:          nextPipelineETag(k, existing.ETag, m.nextPipelineETagSeq()),
	}

	m.pipelines.Set(k, p)

	return cloneMaskedPipeline(&p), nil
}

// GetPipeline returns one pipeline and reports whether If-None-Match matched.
func (m *Mock) GetPipeline(
	ctx context.Context, resourceGroup, factoryName, name, ifNoneMatch string,
) (*driver.Pipeline, bool, error) {
	sub := m.sub(ctx, resourceGroup, factoryName)

	return getChildByName(
		m, m.pipelines, sub, resourceGroup, factoryName, "pipeline", name,
		pipelineKey(sub, resourceGroup, factoryName, name), ifNoneMatch,
		cloneMaskedPipeline, func(p *driver.Pipeline) string { return p.ETag },
	)
}

// DeletePipeline removes a pipeline and reports whether it existed.
//
//nolint:dupl // same child delete as the other resources, distinct store.
func (m *Mock) DeletePipeline(ctx context.Context, resourceGroup, factoryName, name string) (existed bool, err error) {
	sub := m.sub(ctx, resourceGroup, factoryName)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, pipelinesFullType, factoryName, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err = m.requireFactoryLocked(sub, resourceGroup, factoryName); err != nil {
		return false, err
	}

	if by := m.pipelineReferencingLocked(sub, resourceGroup, factoryName, pipelineRefType, name); by != "" {
		return false, referencedByPipelineError(by)
	}

	return m.pipelines.Delete(pipelineKey(sub, resourceGroup, factoryName, name)), nil
}

// ListPipelinesByFactory lists the pipelines of a factory, ordered by ID.
func (m *Mock) ListPipelinesByFactory(ctx context.Context, resourceGroup, factoryName string) ([]driver.Pipeline, error) {
	sub := m.sub(ctx, resourceGroup, factoryName)

	return listChildrenByFactory(
		m, m.pipelines, sub, resourceGroup, factoryName,
		func(p *driver.Pipeline) bool {
			return childOf(p.Subscription, p.ResourceGroup, p.FactoryName, sub, resourceGroup, factoryName)
		},
		cloneMaskedPipeline, func(p *driver.Pipeline) string { return p.ID },
	)
}

func (m *Mock) deletePipelinesLocked(sub, resourceGroup, factoryName string) []string {
	var deleted []string

	for _, k := range m.pipelines.Keys() {
		p, ok := m.pipelines.Get(k)
		if !ok {
			continue
		}

		if childOf(p.Subscription, p.ResourceGroup, p.FactoryName, sub, resourceGroup, factoryName) {
			m.pipelines.Delete(k)

			deleted = append(deleted, p.Name)
		}
	}

	return deleted
}
