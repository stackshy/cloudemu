package driver

// AlloyDBOperationService is the Service of the operations AlloyDB records.
const AlloyDBOperationService = "alloydb"

// AlloyDBClusterResult is the Result of an operation on an AlloyDB cluster.
type AlloyDBClusterResult struct {
	Cluster Cluster
	Info    AlloyDBClusterInfo
}

// AlloyDBInstanceResult is the Result of an operation on an AlloyDB instance.
type AlloyDBInstanceResult struct {
	Instance Instance
	Info     AlloyDBInstanceInfo
}
