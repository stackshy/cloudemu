package memorydb

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
)

// typeInvalidParameterValue answers more than one error.
const typeInvalidParameterValue = "InvalidParameterValueException"

// errorTable holds the MemoryDB faults of an operation on resource, such as
// ClusterNotFoundFault for "Cluster".
func errorTable(resource string) wire.Table[awsjson.Entry] {
	return awsjson.Errors().With(wire.Table[awsjson.Entry]{Codes: map[cerrors.Code]awsjson.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Type: resource + "NotFoundFault"},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Type: resource + "AlreadyExistsFault"},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Type: typeInvalidParameterValue},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Type: typeInvalidParameterValue},
		cerrors.Internal:           {Status: http.StatusInternalServerError, Type: "InternalServerErrorException"},
	}, Reasons: awsjson.Reasons(map[int][]string{
		http.StatusBadRequest: {
			"ACLNotFoundFault",
			"ClusterNotFoundFault",
			"ParameterGroupNotFoundFault",
			"ShardNotFoundFault",
			"SubnetGroupNotFoundFault",
			"UserNotFoundFault",
			mdbdriver.FaultInvalidACLState,
			mdbdriver.FaultInvalidMultiRegionClusterState,
			mdbdriver.FaultInvalidParameterGroupState,
			mdbdriver.FaultSubnetGroupInUse,
		},
	})})
}

// writeErr maps a canonical error to a MemoryDB fault for the given resource
// (e.g. resource="Cluster" → ClusterNotFoundFault / ClusterAlreadyExistsFault).
func writeErr(w http.ResponseWriter, resource string, err error) {
	awsjson.WriteCErr(w, errorTable(resource), err)
}
