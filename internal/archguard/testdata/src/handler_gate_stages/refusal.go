// archguard:path server/aws/sqs/refusal.go
package sqs

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func signed(r *http.Request) error {
	if len(r.Header["Authorization"]) == 0 { // want
		return cerrors.New(cerrors.Unauthenticated, "sign the request") // want
	}

	if len(r.Header["Content-Type"]) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "no content type")
	}

	return nil
}
