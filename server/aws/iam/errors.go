package iam

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// AWS IAM uses a single NoSuchEntity code across every resource type
// (Users, Roles, Policies, Groups, AccessKeys, InstanceProfiles); the SDK
// maps it to *types.NoSuchEntityException for whichever operation it came
// from. Likewise EntityAlreadyExists is the universal duplicate-create code.
const (
	codeNoSuchEntity       = "NoSuchEntity"
	codeEntityAlreadyExist = "EntityAlreadyExists"
	codeValidationError    = "ValidationError"
)

// errorTable holds the IAM error codes.
// https://docs.aws.amazon.com/IAM/latest/APIReference/CommonErrors.html
func errorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{Codes: map[cerrors.Code]awsquery.Entry{
		cerrors.NotFound:           {Status: http.StatusNotFound, Code: codeNoSuchEntity},
		cerrors.AlreadyExists:      {Status: http.StatusConflict, Code: codeEntityAlreadyExist},
		cerrors.InvalidArgument:    {Status: http.StatusBadRequest, Code: "InvalidInput"},
		cerrors.FailedPrecondition: {Status: http.StatusConflict, Code: "DeleteConflict"},
		cerrors.ResourceExhausted:  {Status: http.StatusConflict, Code: "LimitExceeded"},
	}, Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {codeMalformedPolicy, codeValidationError}})})
}

// writeErr writes err as IAM answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, errorTable(), err)
}
