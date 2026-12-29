package driver

// RedisOperationService is the Service of the operations GCP Memorystore for
// Redis records.
const RedisOperationService = "redis"

// RedisLocationTag is the reserved tag that keeps the location a GCP
// Memorystore for Redis instance was created in.
const RedisLocationTag = "cloudemu:gcpLocation"

// The reserved tags with the VPC network and the connect mode of a GCP
// Memorystore instance. The provider reports both on every instance.
const (
	RedisNetworkTag     = "cloudemu:gcpAuthorizedNetwork"
	RedisConnectModeTag = "cloudemu:gcpConnectMode"
)
