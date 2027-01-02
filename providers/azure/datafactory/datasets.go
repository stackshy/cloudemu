package datafactory

import (
	"context"
	"fmt"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/datafactory/driver"
)

// Compile-time check that Mock implements Datasets.
var _ driver.Datasets = (*Mock)(nil)

const (
	datasetsType         = "datasets"
	datasetsFullType     = providerNamespace + "/" + factoriesType + "/" + datasetsType
	linkedServiceRefType = "LinkedServiceReference"
)

func datasetKey(sub, rg, factoryName, name string) string {
	return key(sub, rg, factoryName) + "/" + strings.ToLower(name)
}

func (m *Mock) nextDatasetETagSeq() uint64 {
	var seq uint64

	_ = m.datasetETagSeq.Mutate(func(v *uint64) error {
		*v++
		seq = *v

		return nil
	})

	return seq
}

func nextDatasetETag(k, prevETag string, seq uint64) string {
	return `"` + idgen.SyntheticGUID(fmt.Sprintf("datafactory/dataset/etag/%s/%d/%s", k, seq, prevETag)) + `"`
}

func validateDatasetConfig(cfg *driver.DatasetConfig) (string, error) {
	if cfg.ResourceGroup == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "resource group is required")
	}

	if cfg.FactoryName == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "factory name is required")
	}

	if err := validateChildResourceName("dataset", cfg.Name); err != nil {
		return "", err
	}

	if cfg.Properties == nil {
		return "", cerrors.New(cerrors.InvalidArgument, "dataset properties are required")
	}

	typ, ok := cfg.Properties["type"].(string)
	if !ok || strings.TrimSpace(typ) == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "dataset properties.type must be a non-empty string")
	}

	return extractLinkedServiceRef(cfg.Properties)
}

func extractLinkedServiceRef(props map[string]any) (string, error) {
	raw, ok := props["linkedServiceName"]
	if !ok || raw == nil {
		return "", cerrors.New(cerrors.InvalidArgument, "dataset properties.linkedServiceName is required")
	}

	switch ref := raw.(type) {
	case map[string]any:
		typ, _ := ref["type"].(string)
		refName, _ := ref["referenceName"].(string)

		return validateLinkedServiceRefFields(typ, refName)
	case map[string]string:
		return validateLinkedServiceRefFields(ref["type"], ref["referenceName"])
	default:
		return "", cerrors.New(cerrors.InvalidArgument, "dataset properties.linkedServiceName must be an object")
	}
}

func validateLinkedServiceRefFields(typ, refName string) (string, error) {
	if typ != linkedServiceRefType {
		return "", cerrors.New(cerrors.InvalidArgument, "dataset properties.linkedServiceName.type must be LinkedServiceReference")
	}

	if strings.TrimSpace(refName) == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "dataset properties.linkedServiceName.referenceName must be a non-empty string")
	}

	return refName, nil
}

func datasetLinkedServiceRef(props map[string]any) string {
	ref, _ := extractLinkedServiceRef(props)

	return ref
}

func cloneDataset(ds *driver.Dataset) *driver.Dataset {
	out := *ds
	out.Properties = cloneAnyMap(ds.Properties)

	return &out
}

func cloneMaskedDataset(ds *driver.Dataset) *driver.Dataset {
	out := cloneDataset(ds)
	maskSecureStrings(out.Properties)

	return out
}

// CreateOrUpdateDataset creates or replaces a dataset under an existing factory.
//
//nolint:gocritic // hugeParam: cfg matches the driver interface signature; copied once on entry.
func (m *Mock) CreateOrUpdateDataset(ctx context.Context, cfg driver.DatasetConfig) (*driver.Dataset, error) {
	refName, err := validateDatasetConfig(&cfg)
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

	k := datasetKey(sub, cfg.ResourceGroup, cfg.FactoryName, cfg.Name)
	existing, existed := m.datasets.Get(k)

	if strings.TrimSpace(cfg.IfMatch) != "" {
		if !existed || !etagMatchesStrong(existing.ETag, cfg.IfMatch) {
			return nil, cerrors.Newf(cerrors.Aborted, "if-match etag %s does not match dataset %q", cfg.IfMatch, cfg.Name)
		}
	}

	if _, ok := m.linkedServices.Get(linkedServiceKey(sub, cfg.ResourceGroup, cfg.FactoryName, refName)); !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"the document creation or update failed because of invalid reference %q", refName)
	}

	ds := driver.Dataset{
		ID:            factory.ID + "/" + datasetsType + "/" + cfg.Name,
		Name:          cfg.Name,
		FactoryName:   factory.Name,
		Subscription:  factory.Subscription,
		ResourceGroup: factory.ResourceGroup,
		Properties:    cloneAnyMap(cfg.Properties),
		ETag:          nextDatasetETag(k, existing.ETag, m.nextDatasetETagSeq()),
	}

	m.datasets.Set(k, ds)

	return cloneDataset(&ds), nil
}

// GetDataset returns one dataset and reports whether If-None-Match matched.
func (m *Mock) GetDataset(
	ctx context.Context, resourceGroup, factoryName, name, ifNoneMatch string,
) (*driver.Dataset, bool, error) {
	sub := m.sub(ctx, resourceGroup, factoryName)

	return getChildByName(
		m, m.datasets, sub, resourceGroup, factoryName, "dataset", name,
		datasetKey(sub, resourceGroup, factoryName, name), ifNoneMatch,
		cloneMaskedDataset, func(ds *driver.Dataset) string { return ds.ETag },
	)
}

// DeleteDataset removes a dataset and reports whether it existed.
//
//nolint:dupl // same child delete as the other resources, distinct store.
func (m *Mock) DeleteDataset(ctx context.Context, resourceGroup, factoryName, name string) (existed bool, err error) {
	sub := m.sub(ctx, resourceGroup, factoryName)
	defer m.Extensions().Deleted(ctx, &err, sub, resourceGroup, datasetsFullType, factoryName, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err = m.requireFactoryLocked(sub, resourceGroup, factoryName); err != nil {
		return false, err
	}

	if by := m.pipelineReferencingLocked(sub, resourceGroup, factoryName, datasetRefType, name); by != "" {
		return false, referencedByPipelineError(by)
	}

	return m.datasets.Delete(datasetKey(sub, resourceGroup, factoryName, name)), nil
}

// ListDatasetsByFactory lists the datasets of a factory, ordered by ID.
func (m *Mock) ListDatasetsByFactory(ctx context.Context, resourceGroup, factoryName string) ([]driver.Dataset, error) {
	sub := m.sub(ctx, resourceGroup, factoryName)

	return listChildrenByFactory(
		m, m.datasets, sub, resourceGroup, factoryName,
		func(ds *driver.Dataset) bool {
			return childOf(ds.Subscription, ds.ResourceGroup, ds.FactoryName, sub, resourceGroup, factoryName)
		},
		cloneMaskedDataset, func(ds *driver.Dataset) string { return ds.ID },
	)
}

func (m *Mock) deleteDatasetsLocked(sub, resourceGroup, factoryName string) []string {
	var deleted []string

	for _, k := range m.datasets.Keys() {
		ds, ok := m.datasets.Get(k)
		if !ok {
			continue
		}

		if childOf(ds.Subscription, ds.ResourceGroup, ds.FactoryName, sub, resourceGroup, factoryName) {
			m.datasets.Delete(k)

			deleted = append(deleted, ds.Name)
		}
	}

	return deleted
}

func (m *Mock) datasetReferencingLinkedServiceLocked(sub, resourceGroup, factoryName, lsName string) string {
	all := m.datasets.SortedValues()
	for i := range all {
		if !childOf(all[i].Subscription, all[i].ResourceGroup, all[i].FactoryName, sub, resourceGroup, factoryName) {
			continue
		}

		if strings.EqualFold(datasetLinkedServiceRef(all[i].Properties), lsName) {
			return all[i].Name
		}
	}

	return ""
}
