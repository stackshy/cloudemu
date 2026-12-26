package elasticache

import (
	"flag"
	"net/http"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

var updateErrorsGolden = flag.Bool("update", false, "rewrite testdata/errors.golden from what today's error writers answer")

// errorsGoldenAWSFault stands in for the provider errors that answer
// AWSFault, which the test cannot build.
type errorsGoldenAWSFault struct {
	code cerrors.Code
	r0   string
}

func (e *errorsGoldenAWSFault) Error() string {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage).Error()
}

func (e *errorsGoldenAWSFault) Unwrap() error {
	return cerrors.New(e.code, servetest.ErrorGoldenMessage)
}

func (e *errorsGoldenAWSFault) AWSFault() string { return e.r0 }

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
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "CacheClusterNotFound"})
	})
	reason("writeErr Fault{code=NotFound code=CacheParameterGroupNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "CacheParameterGroupNotFound"})
	})
	reason("writeErr Fault{code=NotFound code=CacheSubnetGroupNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "CacheSubnetGroupNotFoundFault"})
	})
	reason("writeErr Fault{code=NotFound code=NodeGroupNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "NodeGroupNotFoundFault"})
	})
	reason("writeErr Fault{code=NotFound code=ReplicationGroupNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "ReplicationGroupNotFoundFault"})
	})
	reason("writeErr Fault{code=NotFound code=ServerlessCacheNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "ServerlessCacheNotFoundFault"})
	})
	reason("writeErr Fault{code=NotFound code=ServerlessCacheSnapshotNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "ServerlessCacheSnapshotNotFoundFault"})
	})
	reason("writeErr Fault{code=NotFound code=SnapshotNotFoundFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "SnapshotNotFoundFault"})
	})
	reason("writeErr Fault{code=NotFound code=UserGroupNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "UserGroupNotFound"})
	})
	reason("writeErr Fault{code=NotFound code=UserNotFound}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.NotFound, r0: "UserNotFound"})
	})
	reason("writeErr Fault{code=AlreadyExists code=CacheClusterAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "CacheClusterAlreadyExists"})
	})
	reason("writeErr Fault{code=AlreadyExists code=CacheParameterGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "CacheParameterGroupAlreadyExists"})
	})
	reason("writeErr Fault{code=AlreadyExists code=CacheSubnetGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "CacheSubnetGroupAlreadyExists"})
	})
	reason("writeErr Fault{code=AlreadyExists code=ReplicationGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "ReplicationGroupAlreadyExists"})
	})
	reason("writeErr Fault{code=AlreadyExists code=ServerlessCacheAlreadyExistsFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "ServerlessCacheAlreadyExistsFault"})
	})
	reason("writeErr Fault{code=AlreadyExists code=ServerlessCacheSnapshotAlreadyExistsFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "ServerlessCacheSnapshotAlreadyExistsFault"})
	})
	reason("writeErr Fault{code=AlreadyExists code=SnapshotAlreadyExistsFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "SnapshotAlreadyExistsFault"})
	})
	reason("writeErr Fault{code=AlreadyExists code=UserAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "UserAlreadyExists"})
	})
	reason("writeErr Fault{code=AlreadyExists code=UserGroupAlreadyExists}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.AlreadyExists, r0: "UserGroupAlreadyExists"})
	})
	reason("writeErr Fault{code=InvalidArgument code=DefaultUserRequired}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.InvalidArgument, r0: "DefaultUserRequired"})
	})
	reason("writeErr Fault{code=InvalidArgument code=DuplicateUserName}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.InvalidArgument, r0: "DuplicateUserName"})
	})
	reason("writeErr Fault{code=InvalidArgument code=InvalidParameterCombination}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.InvalidArgument, r0: "InvalidParameterCombination"})
	})
	reason("writeErr Fault{code=InvalidArgument code=InvalidParameterValue}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.InvalidArgument, r0: "InvalidParameterValue"})
	})
	reason("writeErr Fault{code=InvalidArgument code=InvalidSubnet}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.InvalidArgument, r0: "InvalidSubnet"})
	})
	reason("writeErr Fault{code=InvalidArgument code=NodeGroupsPerReplicationGroupQuotaExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.InvalidArgument, r0: "NodeGroupsPerReplicationGroupQuotaExceeded"})
	})
	reason("writeErr Fault{code=InvalidArgument code=NodeQuotaForClusterExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.InvalidArgument, r0: "NodeQuotaForClusterExceeded"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=CacheSubnetGroupInUse}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "CacheSubnetGroupInUse"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=DefaultUserAssociatedToUserGroup}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "DefaultUserAssociatedToUserGroup"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidCacheClusterState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "InvalidCacheClusterState"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidCacheParameterGroupState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "InvalidCacheParameterGroupState"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidReplicationGroupState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "InvalidReplicationGroupState"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidServerlessCacheSnapshotStateFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "InvalidServerlessCacheSnapshotStateFault"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidServerlessCacheStateFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "InvalidServerlessCacheStateFault"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=InvalidUserGroupState}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "InvalidUserGroupState"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=NoOperationFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "NoOperationFault"})
	})
	reason("writeErr Fault{code=FailedPrecondition code=SnapshotFeatureNotSupportedFault}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.FailedPrecondition, r0: "SnapshotFeatureNotSupportedFault"})
	})
	reason("writeErr Fault{code=Throttled code=APICallRateForCustomerExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.Throttled, r0: "APICallRateForCustomerExceeded"})
	})
	reason("writeErr Fault{code=ResourceExhausted code=UserGroupQuotaExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.ResourceExhausted, r0: "UserGroupQuotaExceeded"})
	})
	reason("writeErr Fault{code=ResourceExhausted code=UserQuotaExceeded}", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, &errorsGoldenAWSFault{code: cerrors.ResourceExhausted, r0: "UserQuotaExceeded"})
	})
	pair("awsquery.WriteQueryError 400 CacheClusterAlreadyExists", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "CacheClusterAlreadyExists", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 InvalidAction", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidAction", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 InvalidCacheClusterState", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidCacheClusterState", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 InvalidParameterValue", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "InvalidParameterValue", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 400 MissingParameter", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 400, "MissingParameter", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 404 CacheClusterNotFound", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 404, "CacheClusterNotFound", servetest.ErrorGoldenMessage)
	})
	pair("awsquery.WriteQueryError 500 InternalFailure", func(w http.ResponseWriter, r *http.Request) {
		awsquery.WriteQueryError(w, Namespace, 500, "InternalFailure", servetest.ErrorGoldenMessage)
	})
	pair("writeUnsupported", func(w http.ResponseWriter, r *http.Request) { writeUnsupported(w, "what") })

	servetest.CheckErrorsGolden(t, "testdata/errors.golden", *updateErrorsGolden, cases)
}
