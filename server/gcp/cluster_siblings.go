package gcp

import (
	alloydbsrv "github.com/stackshy/cloudemu/v2/server/gcp/alloydb"
	gkesrv "github.com/stackshy/cloudemu/v2/server/gcp/gke"
	managedkafkasrv "github.com/stackshy/cloudemu/v2/server/gcp/managedkafka"
	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// GKE, AlloyDB and Managed Kafka all serve
// /v1/projects/{p}/locations/{l}/clusters[/{c}]. These adapters give each of
// them a read-only view of the other two, so they route that collection by
// ownership. A view answers with the scoping its own service has: GKE clusters
// are keyed by location (the GKE mock is project-agnostic), and AlloyDB serves
// every cluster it holds for any project and location. They call only route
// probes, so no interceptor sees them.

var (
	_ managedkafkasrv.ClusterSibling = gkeClusterSibling{}
	_ managedkafkasrv.ClusterSibling = alloyDBClusterSibling{}
	_ managedkafkasrv.ClusterSibling = kafkaSibling{}
	_ gkesrv.ClusterOwner            = alloyDBClusterSibling{}
	_ alloydbsrv.GKENamer            = gkedriver.GKE(nil)
)

type gkeClusterSibling struct{ m gkedriver.GKE }

func (s gkeClusterSibling) HasClusters(_, location string) bool { return s.m.HasClusters(location) }

func (s gkeClusterSibling) OwnsCluster(_, location, id string) bool {
	return s.m.OwnsCluster(location, id)
}

// alloyDBClusterSibling holds nil when the driver is not an AlloyDB one, which
// owns no AlloyDB cluster.
type alloyDBClusterSibling struct{ db rdbdriver.AlloyDB }

func newAlloyDBClusterSibling(db rdbdriver.RelationalDB) alloyDBClusterSibling {
	alloy, _ := db.(rdbdriver.AlloyDB)

	return alloyDBClusterSibling{db: alloy}
}

func (s alloyDBClusterSibling) HasClusters(_, _ string) bool {
	return s.db != nil && s.db.HasClusters()
}

func (s alloyDBClusterSibling) OwnsCluster(_, _, id string) bool {
	return s.db != nil && s.db.OwnsCluster(id)
}

// kafkaSibling is Managed Kafka's view when GKE and AlloyDB are both mounted.
// Lists consult GKE only, so they route as before; items see both, so a
// labels-only PATCH of an AlloyDB cluster is not claimed by Kafka.
type kafkaSibling struct {
	gke   gkeClusterSibling
	alloy alloyDBClusterSibling
}

func (s kafkaSibling) HasClusters(project, location string) bool {
	return s.gke.HasClusters(project, location)
}

func (s kafkaSibling) OwnsCluster(project, location, id string) bool {
	return s.gke.OwnsCluster(project, location, id) || s.alloy.OwnsCluster(project, location, id)
}
