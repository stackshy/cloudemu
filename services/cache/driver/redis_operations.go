package driver

// RedisOperationService is the Service of the operations GCP Memorystore for
// Redis records.
const RedisOperationService = "redis"

// RedisLocationTag is the reserved tag that keeps the location a GCP
// Memorystore for Redis instance was created in.
const RedisLocationTag = "cloudemu:gcpLocation"

// The reserved tags with the VPC network and the connect mode of a GCP
// Memorystore instance. CacheInfo reports both in fields of their own.
const (
	RedisNetworkTag     = "cloudemu:gcpAuthorizedNetwork"
	RedisConnectModeTag = "cloudemu:gcpConnectMode"

	// RedisZoneTag and RedisAlternativeZoneTag keep locationId and
	// alternativeLocationId.
	RedisZoneTag            = "cloudemu:gcpLocationId"
	RedisAlternativeZoneTag = "cloudemu:gcpAlternativeLocationId"
)
