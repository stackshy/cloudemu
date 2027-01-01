package kusto

import (
	"context"
	"maps"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// CreateOrUpdateDatabase creates or replaces a database.
//
//cloudemu:operation arm
func (m *Mock) CreateOrUpdateDatabase(
	_ context.Context, cluster driver.ClusterRef, name string, in driver.DatabaseInput,
) (db *driver.Database, created bool, err error) {
	var out driver.Database

	err = m.mutateDatabases(cluster, func(d *clusterData) error {
		old, existed := d.Databases[databaseKey(name)]
		now := m.now()

		out = driver.Database{
			Subscription: d.Cluster.Subscription, ResourceGroup: d.Cluster.ResourceGroup, ClusterName: d.Cluster.Name,
			Name: name, Location: orString(in.Location, d.Cluster.Location),
			SoftDeletePeriod: in.SoftDeletePeriod, HotCachePeriod: in.HotCachePeriod, IsFollowed: orBool(in.IsFollowed, nil),
			CreatedAt: now, UpdatedAt: now,
		}

		if existed {
			out.Name, out.CreatedAt = old.Name, old.CreatedAt
		}

		if d.Databases == nil {
			d.Databases = map[string]driver.Database{}
		}

		d.Databases[databaseKey(name)] = out
		created = !existed

		return nil
	})
	if err != nil {
		return nil, false, err
	}

	return clonePtr(out), created, nil
}

// UpdateDatabase replaces the settings in given.
//
//cloudemu:operation arm
func (m *Mock) UpdateDatabase(
	_ context.Context, cluster driver.ClusterRef, name string, in driver.DatabaseInput,
) (*driver.Database, error) {
	var out driver.Database

	err := m.mutateDatabases(cluster, func(d *clusterData) error {
		db, ok := d.Databases[databaseKey(name)]
		if !ok {
			return databaseNotFound(name)
		}

		db.Location = orString(in.Location, db.Location)
		db.SoftDeletePeriod = orString(in.SoftDeletePeriod, db.SoftDeletePeriod)
		db.HotCachePeriod = orString(in.HotCachePeriod, db.HotCachePeriod)
		db.IsFollowed = orBool(in.IsFollowed, db.IsFollowed)
		db.UpdatedAt = m.now()

		d.Databases[databaseKey(name)] = db
		out = db

		return nil
	})
	if err != nil {
		return nil, err
	}

	return clonePtr(out), nil
}

// GetDatabase returns one database.
func (m *Mock) GetDatabase(_ context.Context, cluster driver.ClusterRef, name string) (*driver.Database, error) {
	d, err := m.cluster(cluster)
	if err != nil {
		return nil, err
	}

	db, ok := d.Databases[databaseKey(name)]
	if !ok {
		return nil, databaseNotFound(name)
	}

	return clonePtr(db), nil
}

// ListDatabases returns the databases of a cluster, ordered by name.
func (m *Mock) ListDatabases(_ context.Context, cluster driver.ClusterRef) ([]driver.Database, error) {
	d, err := m.cluster(cluster)
	if err != nil {
		return nil, err
	}

	out := make([]driver.Database, 0, len(d.Databases))
	for _, key := range slices.Sorted(maps.Keys(d.Databases)) {
		out = append(out, d.Databases[key].Clone())
	}

	return out, nil
}

// DeleteDatabase deletes a database with its tables.
//
//cloudemu:operation arm
func (m *Mock) DeleteDatabase(ctx context.Context, cluster driver.ClusterRef, name string) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, cluster.Subscription, cluster.ResourceGroup, "Microsoft.Kusto/clusters/databases",
		cluster.Name, name)

	m.mu.Lock()
	defer m.mu.Unlock()

	var query string

	err = m.mutateDatabases(cluster, func(d *clusterData) error {
		_, existed = d.Databases[databaseKey(name)]
		delete(d.Databases, databaseKey(name))

		query = queryName(&d.Cluster)

		return nil
	})
	if err != nil {
		return false, err
	}

	return existed, m.purgeTables(databasePrefix(driver.QueryDatabase{Cluster: query, Name: name}))
}

// mutateDatabases changes the databases of a cluster with fn.
func (m *Mock) mutateDatabases(cluster driver.ClusterRef, fn func(*clusterData) error) error {
	found, err := m.clusters.Mutate(clusterKey(cluster), fn)
	if err != nil {
		return err
	}

	if !found {
		return clusterNotFound(cluster)
	}

	return nil
}

// databaseKey is the key of a database in its cluster. Database names are
// case-insensitive.
func databaseKey(name string) string { return strings.ToLower(name) }

func databaseNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "database not found: %s", name)
}
