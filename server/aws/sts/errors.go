package sts

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// errorTable holds the STS error codes.
// https://docs.aws.amazon.com/STS/latest/APIReference/API_AssumeRole.html
func errorTable() wire.Table[awsquery.Entry] {
	return awsquery.QueryErrors().With(wire.Table[awsquery.Entry]{
		Reasons: awsquery.Reasons(map[int][]string{http.StatusBadRequest: {"MalformedPolicyDocument"}}),
	})
}

// writeErr writes err as STS answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, errorTable(), err)
}
