package cloudfront

import "net/http"

// OperationName returns the CloudFront API operation of a request for CloudTrail.
func (*Handler) OperationName(r *http.Request) string {
	op, _ := classify(r)

	return op
}
