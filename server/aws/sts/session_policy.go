package sts

import (
	"net/http"
	"strconv"
	"strings"

	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// readSessionPolicies puts the session policies of a request on owner.
func readSessionPolicies(r *http.Request, owner *iamdriver.SessionOwner) {
	owner.SessionPolicy = r.Form.Get("Policy")
	owner.SessionPolicyARNs = strings.Join(policyARNs(r), " ")
}

// policyARNs reads the managed session policies of a request
// (PolicyArns.member.N.arn).
func policyARNs(r *http.Request) []string {
	var out []string

	for i := 1; i <= maxSessionTags; i++ {
		arn := r.Form.Get("PolicyArns.member." + strconv.Itoa(i) + ".arn")
		if arn == "" {
			break
		}

		out = append(out, arn)
	}

	return out
}
