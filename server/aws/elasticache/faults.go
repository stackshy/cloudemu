package elasticache

import (
	"net/http"

	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// awsFaulter is an error that names its ElastiCache wire fault code. The
// provider's typed Fault implements it.
type awsFaulter interface {
	AWSFault() string
}

// faultStatus is the HTTP status ElastiCache answers each fault code with, from
// the botocore model (error.httpStatusCode). Note that CacheSubnetGroupNotFound
// is a 400 in the real API, unlike most not-found faults.
func faultStatus(code string) int {
	switch code {
	case cachedriver.FaultCacheClusterNotFound,
		cachedriver.FaultReplicationGroupNotFound,
		cachedriver.FaultNodeGroupNotFound,
		cachedriver.FaultUserNotFound,
		cachedriver.FaultUserGroupNotFound,
		cachedriver.FaultServerlessCacheNotFound,
		cachedriver.FaultServerlessSnapshotNotFound,
		cachedriver.FaultCacheParameterGroupNotFound,
		cachedriver.FaultSnapshotNotFound:
		return http.StatusNotFound
	default:
		return http.StatusBadRequest
	}
}

// Fault codes of the errors that carry none, see errorTable.
const (
	codeClusterNotFound      = cachedriver.FaultCacheClusterNotFound
	codeClusterAlreadyExists = cachedriver.FaultCacheClusterAlreadyExists
	codeInvalidClusterState  = cachedriver.FaultInvalidCacheClusterState
)
