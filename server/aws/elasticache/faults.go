package elasticache

import (
	"net/http"

	ecprovider "github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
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
	case ecprovider.FaultCacheClusterNotFound,
		ecprovider.FaultReplicationGroupNotFound,
		ecprovider.FaultNodeGroupNotFound,
		ecprovider.FaultUserNotFound,
		ecprovider.FaultUserGroupNotFound,
		ecprovider.FaultServerlessCacheNotFound,
		ecprovider.FaultServerlessSnapshotNotFound,
		ecprovider.FaultCacheParameterGroupNotFound,
		ecprovider.FaultSnapshotNotFound:
		return http.StatusNotFound
	default:
		return http.StatusBadRequest
	}
}

// Fault codes of the errors that carry none, see errorTable.
const (
	codeClusterNotFound      = ecprovider.FaultCacheClusterNotFound
	codeClusterAlreadyExists = ecprovider.FaultCacheClusterAlreadyExists
	codeInvalidClusterState  = ecprovider.FaultInvalidCacheClusterState
)
