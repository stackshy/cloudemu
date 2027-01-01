package elasticache

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// TestErrorsGolden pins what this package's error writers answer today:
// every cerrors code through each writer that takes an error, every reason,
// exception, sentinel or message keyword a writer tells apart, and every
// explicit (status, code) pair a handler passes to a writer. An F1 commit may
// change only the codes it names; an m-commit changes nothing.
func TestErrorsGolden(t *testing.T) {
	var cases []servetest.ErrorCase

	add := func(section, name string, write func(w http.ResponseWriter, r *http.Request)) {
		cases = append(cases, servetest.ErrorCase{Section: section, Name: name, Write: write})
	}
	codes := func(writer string, write func(w http.ResponseWriter, r *http.Request, err error)) {
		for _, code := range []cerrors.Code{
			cerrors.NotFound, cerrors.AlreadyExists, cerrors.InvalidArgument, cerrors.FailedPrecondition, cerrors.PermissionDenied,
			cerrors.Throttled, cerrors.Internal, cerrors.Unimplemented, cerrors.ResourceExhausted, cerrors.Unavailable,
			cerrors.Unauthenticated, cerrors.Aborted,
		} {
			add(servetest.ErrorSectionCodes, writer+" "+code.String(), func(w http.ResponseWriter, r *http.Request) {
				write(w, r, cerrors.New(code, servetest.ErrorGoldenMessage))
			})
		}
	}
	reason := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionReasons, name, write)
	}
	pair := func(name string, write func(w http.ResponseWriter, r *http.Request)) {
		add(servetest.ErrorSectionPairs, name, write)
	}

	codes("writeErr", func(w http.ResponseWriter, r *http.Request, err error) { writeErr(w, err) })
	reason("writeErr Fault{code=NotFound code=CacheClusterNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "CacheClusterNotFound", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=CacheParameterGroupNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "CacheParameterGroupNotFound", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=CacheSubnetGroupNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "CacheSubnetGroupNotFoundFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=NodeGroupNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "NodeGroupNotFoundFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=ReplicationGroupNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ReplicationGroupNotFoundFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=ServerlessCacheNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ServerlessCacheNotFoundFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=ServerlessCacheSnapshotNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "ServerlessCacheSnapshotNotFoundFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=SnapshotNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "SnapshotNotFoundFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=UserGroupNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "UserGroupNotFound", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=NotFound code=UserNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.NotFound, "UserNotFound", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=CacheClusterAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "CacheClusterAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=CacheParameterGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "CacheParameterGroupAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=CacheSubnetGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "CacheSubnetGroupAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=ReplicationGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ReplicationGroupAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=ServerlessCacheAlreadyExistsFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ServerlessCacheAlreadyExistsFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=ServerlessCacheSnapshotAlreadyExistsFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "ServerlessCacheSnapshotAlreadyExistsFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=SnapshotAlreadyExistsFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "SnapshotAlreadyExistsFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=UserAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "UserAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=AlreadyExists code=UserGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.AlreadyExists, "UserGroupAlreadyExists", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=InvalidArgument code=DefaultUserRequired}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "DefaultUserRequired", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=InvalidArgument code=DuplicateUserName}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "DuplicateUserName", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=InvalidArgument code=InvalidParameterCombination}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterCombination", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=InvalidArgument code=InvalidParameterValue}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidParameterValue", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=InvalidArgument code=InvalidSubnet}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidSubnet", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=InvalidArgument code=NodeGroupsPerReplicationGroupQuotaExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "NodeGroupsPerReplicationGroupQuotaExceeded", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=InvalidArgument code=NodeQuotaForClusterExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "NodeQuotaForClusterExceeded", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=CacheSubnetGroupInUse}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "CacheSubnetGroupInUse", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=DefaultUserAssociatedToUserGroup}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "DefaultUserAssociatedToUserGroup", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidCacheClusterState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidCacheClusterState", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidCacheParameterGroupState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidCacheParameterGroupState", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidReplicationGroupState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidReplicationGroupState", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidServerlessCacheSnapshotStateFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidServerlessCacheSnapshotStateFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidServerlessCacheStateFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidServerlessCacheStateFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidUserGroupState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidUserGroupState", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=NoOperationFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "NoOperationFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=FailedPrecondition code=SnapshotFeatureNotSupportedFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "SnapshotFeatureNotSupportedFault", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=Throttled code=APICallRateForCustomerExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.Throttled, "APICallRateForCustomerExceeded", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=ResourceExhausted code=UserGroupQuotaExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "UserGroupQuotaExceeded", servetest.ErrorGoldenMessage))
	})
	reason("writeErr Fault{code=ResourceExhausted code=UserQuotaExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.ResourceExhausted, "UserQuotaExceeded", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 CacheClusterAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.AlreadyExists, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Unimplemented, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 InvalidCacheClusterState", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.FailedPrecondition, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 400 MissingParameter", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "MissingParameter", servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 404 CacheClusterNotFound", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.NotFound, servetest.ErrorGoldenMessage))
	})
	pair("awsquery.WriteQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, cerrors.New(cerrors.Internal, servetest.ErrorGoldenMessage))
	})
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w, "what") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
