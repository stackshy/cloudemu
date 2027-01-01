package kusto

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	defaultLocation = "eastus"

	// queryHostSuffix ends the host names of a cluster's query and ingestion
	// endpoints; ingestPrefix starts the ingestion one.
	queryHostSuffix = ".kusto.windows.net"
	ingestPrefix    = "ingest-"

	// The defaults ARM fills in when a create leaves a property out.
	defaultEngineType          = "V3"
	defaultPublicNetworkAccess = "Enabled"
	defaultPublicIPType        = "IPv4"
	defaultRestrictOutbound    = "Disabled"
	defaultSKUName             = "Standard_D11_v2"
	defaultSKUTier             = "Standard"
)

// CreateOrUpdateCluster creates a cluster, or replaces the settings of an
// existing one.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) CreateOrUpdateCluster(
	_ context.Context, ref driver.ClusterRef, in driver.ClusterInput,
) (cluster *driver.Cluster, created bool, err error) {
	if in.Location == "" {
		in.Location = defaultLocation
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var out driver.Cluster

	found, err := m.clusters.Mutate(clusterKey(ref), func(d *clusterData) error {
		if !sameLocation(d.Cluster.Location, in.Location) {
			return locationChange(d.Cluster.Location, in.Location)
		}

		m.configure(&d.Cluster, &in)
		out = d.Cluster

		return nil
	})
	if err != nil {
		return nil, false, err
	}

	if found {
		return clonePtr(out), false, nil
	}

	if m.nameTaken(ref.Name, in.Location) {
		return nil, false, cerrors.Newf(cerrors.AlreadyExists,
			"Cluster name '%s' is already in use in location '%s'.", ref.Name, in.Location)
	}

	out = driver.Cluster{
		Subscription: ref.Subscription, ResourceGroup: ref.ResourceGroup, Name: ref.Name,
		State: driver.StateRunning,
	}
	m.configure(&out, &in)
	out.CreatedAt = out.UpdatedAt
	m.clusters.Set(clusterKey(ref), clusterData{Cluster: out})

	return clonePtr(out), true, nil
}

// configure replaces the settable part of c with in, filled with defaults.
func (m *Mock) configure(c *driver.Cluster, in *driver.ClusterInput) {
	c.Location = in.Location
	c.Tags = maps.Clone(in.Tags)
	c.Zones = slices.Clone(in.Zones)
	c.SKU = withSKUDefaults(in.SKU)
	c.Settings = withDefaults(&in.Settings)
	c.URI = "https://" + c.Name + "." + region(c.Location) + queryHostSuffix
	c.DataIngestionURI = "https://" + ingestPrefix + c.Name + "." + region(c.Location) + queryHostSuffix
	c.UpdatedAt = m.now()
}

// nameTaken reports whether a cluster named name is in location. The name is
// a DNS label there, whatever the resource group.
func (m *Mock) nameTaken(name, location string) bool {
	return m.clusters.Any(func(_ string, d clusterData) bool {
		return strings.EqualFold(d.Cluster.Name, name) && sameLocation(d.Cluster.Location, location)
	})
}

// UpdateCluster replaces the settings in given. ARM replaces the tags as a
// whole.
//
//cloudemu:operation arm
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) UpdateCluster(_ context.Context, ref driver.ClusterRef, in driver.ClusterInput) (*driver.Cluster, error) {
	return m.mutateCluster(ref, func(c *driver.Cluster) error {
		if in.Location != "" && !sameLocation(c.Location, in.Location) {
			return locationChange(c.Location, in.Location)
		}

		if in.Tags != nil {
			c.Tags = maps.Clone(in.Tags)
		}

		if in.Zones != nil {
			c.Zones = slices.Clone(in.Zones)
		}

		if in.SKU != nil {
			c.SKU = withSKUDefaults(in.SKU)
		}

		c.Settings = overlay(&c.Settings, &in.Settings)
		c.UpdatedAt = m.now()

		return nil
	})
}

// GetCluster returns one cluster.
func (m *Mock) GetCluster(_ context.Context, ref driver.ClusterRef) (*driver.Cluster, error) {
	d, err := m.cluster(ref)
	if err != nil {
		return nil, err
	}

	return clonePtr(d.Cluster), nil
}

// ListClusters returns the clusters of a subscription, or of one resource
// group.
func (m *Mock) ListClusters(_ context.Context, subscription, resourceGroup string) ([]driver.Cluster, error) {
	out := []driver.Cluster{}

	clusters := m.clusters.SortedValues()
	for i := range clusters {
		d := &clusters[i]
		if !strings.EqualFold(d.Cluster.Subscription, subscription) {
			continue
		}

		if resourceGroup == "" || strings.EqualFold(d.Cluster.ResourceGroup, resourceGroup) {
			out = append(out, d.Cluster.Clone())
		}
	}

	return out, nil
}

// DeleteCluster deletes a cluster with its databases and their tables.
//
//cloudemu:operation arm
func (m *Mock) DeleteCluster(ctx context.Context, ref driver.ClusterRef) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.Kusto/clusters", ref.Name)

	m.mu.Lock()
	defer m.mu.Unlock()

	d, ok := m.clusters.Get(clusterKey(ref))
	if !ok {
		return false, nil
	}

	return true, m.dropCluster(&d.Cluster)
}

// StartCluster sets a cluster to Running.
//
//cloudemu:operation arm
func (m *Mock) StartCluster(_ context.Context, ref driver.ClusterRef) error {
	return m.setState(ref, driver.StateRunning)
}

// StopCluster sets a cluster to Stopped.
//
//cloudemu:operation arm
func (m *Mock) StopCluster(_ context.Context, ref driver.ClusterRef) error {
	return m.setState(ref, driver.StateStopped)
}

func (m *Mock) setState(ref driver.ClusterRef, state string) error {
	_, err := m.mutateCluster(ref, func(c *driver.Cluster) error {
		c.State = state
		c.UpdatedAt = m.now()

		return nil
	})

	return err
}

// dropCluster deletes c and the tables of its databases. The caller holds m.mu
// for writing.
func (m *Mock) dropCluster(c *driver.Cluster) error {
	m.clusters.Delete(clusterKey(driver.ClusterRef{Subscription: c.Subscription, ResourceGroup: c.ResourceGroup, Name: c.Name}))

	return m.purgeTables(clusterPrefix(queryName(c)))
}

// Purge deletes every cluster of a resource group.
func (m *Mock) Purge(_ context.Context, in scope.Scope) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, d := range m.clusters.All() { //nolint:gocritic // rangeValCopy: a map of a few clusters
		sc := scope.Scope{Subscription: d.Cluster.Subscription, ResourceGroup: d.Cluster.ResourceGroup}
		if sc.InResourceGroup(in.Subscription, in.ResourceGroup) {
			if err := m.dropCluster(&d.Cluster); err != nil {
				return err
			}
		}
	}

	return nil
}

// cluster returns the stored cluster ref names. It is shared and read-only.
func (m *Mock) cluster(ref driver.ClusterRef) (clusterData, error) {
	d, ok := m.clusters.Get(clusterKey(ref))
	if !ok {
		return clusterData{}, clusterNotFound(ref)
	}

	return d, nil
}

// mutateCluster changes a cluster with fn and returns it.
func (m *Mock) mutateCluster(ref driver.ClusterRef, fn func(*driver.Cluster) error) (*driver.Cluster, error) {
	var out driver.Cluster

	found, err := m.clusters.Mutate(clusterKey(ref), func(d *clusterData) error {
		if err := fn(&d.Cluster); err != nil {
			return err
		}

		out = d.Cluster

		return nil
	})
	if err != nil {
		return nil, err
	}

	if !found {
		return nil, clusterNotFound(ref)
	}

	return clonePtr(out), nil
}

func clusterNotFound(ref driver.ClusterRef) error {
	return cerrors.Newf(cerrors.NotFound, "cluster not found: %s", ref.Name)
}

func locationChange(current, requested string) error {
	return cerrors.Newf(cerrors.FailedPrecondition,
		"The provided location '%s' is not the same as the existing resource location '%s'.", requested, current)
}

// region returns the region name of a location: "West US" and "westus" are one
// region to ARM.
func region(location string) string { return strings.ToLower(strings.ReplaceAll(location, " ", "")) }

func sameLocation(a, b string) bool { return region(a) == region(b) }

func withSKUDefaults(in *driver.SKU) driver.SKU {
	if in == nil || in.Name == "" {
		return driver.SKU{Name: defaultSKUName, Tier: defaultSKUTier}
	}

	out := in.Clone()
	if out.Tier == "" {
		out.Tier = defaultSKUTier
	}

	return out
}

func withDefaults(in *driver.ClusterSettings) driver.ClusterSettings {
	yes, no := true, false

	return overlay(&driver.ClusterSettings{
		EngineType:             defaultEngineType,
		PublicNetworkAccess:    defaultPublicNetworkAccess,
		PublicIPType:           defaultPublicIPType,
		RestrictOutbound:       defaultRestrictOutbound,
		EnableStreamingIngest:  &no,
		EnableDiskEncryption:   &no,
		EnableDoubleEncryption: &no,
		EnablePurge:            &no,
		EnableAutoStop:         &yes,
	}, in)
}

// overlay returns base with the fields in sets replaced.
func overlay(base, in *driver.ClusterSettings) driver.ClusterSettings {
	return driver.ClusterSettings{
		EngineType:             orString(in.EngineType, base.EngineType),
		PublicNetworkAccess:    orString(in.PublicNetworkAccess, base.PublicNetworkAccess),
		PublicIPType:           orString(in.PublicIPType, base.PublicIPType),
		RestrictOutbound:       orString(in.RestrictOutbound, base.RestrictOutbound),
		EnableStreamingIngest:  orBool(in.EnableStreamingIngest, base.EnableStreamingIngest),
		EnableDiskEncryption:   orBool(in.EnableDiskEncryption, base.EnableDiskEncryption),
		EnableDoubleEncryption: orBool(in.EnableDoubleEncryption, base.EnableDoubleEncryption),
		EnablePurge:            orBool(in.EnablePurge, base.EnablePurge),
		EnableAutoStop:         orBool(in.EnableAutoStop, base.EnableAutoStop),
	}
}

func orString(v, fallback string) string {
	if v == "" {
		return fallback
	}

	return v
}

// orBool returns a copy of v, or of fallback when v is nil.
func orBool(v, fallback *bool) *bool {
	if v == nil {
		v = fallback
	}

	if v == nil {
		return nil
	}

	b := *v

	return &b
}

// clonePtr returns a pointer to a copy of v.
func clonePtr[T interface{ Clone() T }](v T) *T {
	c := v.Clone()

	return &c
}
