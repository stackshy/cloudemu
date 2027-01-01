package eks

import "net/http"

// OperationName returns the EKS API operation of a request for CloudTrail, or
// "" when the method and path match no operation. It is the operation classify
// names, which ServeHTTP runs and IAM authorizes.
func (*Handler) OperationName(r *http.Request) string {
	op, _ := classify(r)

	return op
}
