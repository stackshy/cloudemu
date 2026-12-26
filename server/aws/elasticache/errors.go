package elasticache

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	ecprovider "github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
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

// errorTable holds the codes of an error without a fault code, such as a request
// that does not parse.
func errorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: ecprovider.FaultCacheClusterNotFound},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: ecprovider.FaultCacheClusterAlreadyExists},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidParameterValue"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: ecprovider.FaultInvalidCacheClusterState},
	}})
}

// writeErr writes err as ElastiCache answers it. A typed fault carries its wire
// code; the message never begins with a code.
func writeErr(w http.ResponseWriter, err error) {
	var f awsFaulter
	if errors.As(err, &f) {
		awsquery.WriteQueryError(w, Namespace, faultStatus(f.AWSFault()), f.AWSFault(), cerrors.Message(err))
		return
	}

	awsquery.WriteQueryCErr(w, Namespace, errorTable(), err)
}
