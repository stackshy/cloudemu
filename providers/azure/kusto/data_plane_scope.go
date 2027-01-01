package kusto

import (
	"context"
	"net/url"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kusto/driver"
)

// defaultCluster holds the tables of clients that name no cluster, such as one
// pointed at 127.0.0.1. It is not an ARM resource and has every database a
// client names. The query name of a real cluster has a region, so none is
// taken for it.
const defaultCluster = "cloudemu"

// ResolveCluster returns the query name of the cluster name names, or the
// default cluster for an empty name.
//
//cloudemu:nointercept a routing lookup on the data plane; no Azure operation
func (m *Mock) ResolveCluster(_ context.Context, name string) (string, error) {
	if name == "" || name == defaultCluster {
		return defaultCluster, nil
	}

	d, err := m.queryCluster(name)
	if err != nil {
		return "", err
	}

	return queryName(&d.Cluster), nil
}

// queryCluster returns the cluster whose query host starts with name.
func (m *Mock) queryCluster(name string) (clusterData, error) {
	found := m.clusters.Filter(func(_ string, d clusterData) bool { return strings.EqualFold(queryName(&d.Cluster), name) })
	for _, d := range found { //nolint:gocritic // rangeValCopy: at most one cluster
		return d, nil
	}

	return clusterData{}, cerrors.Newf(cerrors.NotFound, "Cluster '%s' was not found.", name)
}

// requireDatabase returns an error unless db exists.
func (m *Mock) requireDatabase(db driver.QueryDatabase) error {
	if db.Cluster == "" || db.Cluster == defaultCluster {
		return nil
	}

	d, err := m.queryCluster(db.Cluster)
	if err != nil {
		return err
	}

	if _, ok := d.Databases[databaseKey(db.Name)]; !ok {
		return entityNotFound("Database", db.Name)
	}

	return nil
}

// queryName is the part of a cluster's query host before the Kusto suffix,
// <name>.<region>. It is unique, because a name is taken once per region.
func queryName(c *driver.Cluster) string { return strings.ToLower(c.Name) + "." + region(c.Location) }

// clusterPrefix starts the store key of every table of a cluster.
func clusterPrefix(cluster string) string {
	if cluster == "" {
		cluster = defaultCluster
	}

	return url.PathEscape(strings.ToLower(cluster)) + "/"
}

// databasePrefix starts the store key of every table of db. Kusto names are
// case-insensitive, and the escaping keeps "/" out of them.
func databasePrefix(db driver.QueryDatabase) string {
	return clusterPrefix(db.Cluster) + url.PathEscape(databaseKey(db.Name)) + "/"
}

// purgeTables deletes the tables whose key starts with prefix. The caller
// holds m.mu for writing.
func (m *Mock) purgeTables(prefix string) error {
	_, err := m.tables.DeleteWhere(func(key string, _ tableData) (bool, error) { return strings.HasPrefix(key, prefix), nil })

	return err
}

// entityNotFound is the error of a data-plane call on a missing entity.
func entityNotFound(kind, name string) error {
	return cerrors.NewReasonf(cerrors.NotFound, driver.ReasonEntityNotFound, "Entity ID '%s' of kind '%s' was not found.", name, kind)
}
