package sts

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// writeErr writes err as STS answers it.
func writeErr(w http.ResponseWriter, err error) {
	awsquery.WriteQueryCErr(w, Namespace, awsquery.QueryErrors(), err)
}
