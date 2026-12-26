package rds

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func errInstanceNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
}

func errClusterNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
}

func errSnapshotNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "DB snapshot %q not found", id)
}

func errClusterSnapshotNotFound(id string) error {
	return cerrors.Newf(cerrors.NotFound, "DB cluster snapshot %q not found", id)
}

const codeInvalidParameterCombination = "InvalidParameterCombination"

// errorTable holds the RDS error codes of err. The fault of a missing, taken or
// busy resource names its type, which only the message carries.
func errorTable(err error) wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: notFoundCode(err)},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: alreadyExistsCode(err)},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidParameterValue"},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: invalidStateCode(err)},
	}, Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {codeInvalidParameterCombination}})})
}

// writeErr writes err as RDS answers it.
func writeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, rdsdriver.ErrInvalidParameterCombination) {
		err = cerrors.NewReason(cerrors.InvalidArgument, codeInvalidParameterCombination, cerrors.Message(err))
	}

	awsquery.WriteQueryCErr(w, Namespace, errorTable(err), err)
}
