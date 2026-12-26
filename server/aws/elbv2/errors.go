package elbv2

import (
	"errors"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// errorTable holds the ELBv2 error codes of err. The code of a missing, taken or
// busy resource names its type, which only the message carries.
func errorTable(err error) wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusBadRequest, Code: notFoundCode(err)},
		cerrors.AlreadyExists:      {Status: http.StatusBadRequest, Code: duplicateNameCode(err)},
		cerrors.FailedPrecondition: {Status: http.StatusBadRequest, Code: failedPreconditionCode(err)},
		cerrors.ResourceExhausted:  {Status: http.StatusBadRequest, Code: "TooManyCertificates"},
	}})
}

// writeErr writes err as ELBv2 answers it. A CodedError names its own code.
func writeErr(w http.ResponseWriter, err error) {
	var coded *lbdriver.CodedError
	if errors.As(err, &coded) {
		awsquery.WriteQueryError(w, Namespace, http.StatusBadRequest, coded.Code, coded.Message)
		return
	}

	awsquery.WriteQueryCErr(w, Namespace, errorTable(err), err)
}
