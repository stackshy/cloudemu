package route53

import "net/http"

// OperationName returns the Route 53 API operation of a request for CloudTrail.
func (*Handler) OperationName(r *http.Request) string {
	op, _ := classify(r)

	return op
}
