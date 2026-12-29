package sts_test

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"
)

const (
	allowAll     = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`
	allowGetRole = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"iam:GetRole","Resource":"*"}]}`
)

// TestSessionPolicyLimitsTheSession: a session can do only what both its role
// and its session policies allow.
func TestSessionPolicyLimitsTheSession(t *testing.T) {
	e := newEnforcedSTS(t)
	caller := e.user("caller", allowStsAR)
	roleARN := e.role("admin", "", trustOf(trustStmt(`"sts:AssumeRole"`, awsPrincipal(callerARN), "")), allowAll)
	managed := []ststypes.PolicyDescriptorType{{Arn: aws.String(e.policy("get-role", allowGetRole))}}

	for _, tc := range []struct {
		name  string
		in    awssts.AssumeRoleInput
		limit bool
	}{
		{"no session policy", awssts.AssumeRoleInput{}, false},
		{"inline", awssts.AssumeRoleInput{Policy: aws.String(allowGetRole)}, true},
		{"managed", awssts.AssumeRoleInput{PolicyArns: managed}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.RoleArn = aws.String(roleARN)

			creds, err := e.assume(caller, &in)
			wantAssume(t, err, true)

			if _, err = e.iam(creds).GetRole(t.Context(), &awsiam.GetRoleInput{RoleName: aws.String("admin")}); err != nil {
				t.Errorf("GetRole, which both policies allow: %v", err)
			}

			_, err = e.iam(creds).ListUsers(t.Context(), &awsiam.ListUsersInput{})

			switch {
			case !tc.limit && err != nil:
				t.Errorf("ListUsers without a session policy: %v", err)
			case tc.limit && (errCode(err) != "AccessDenied" || !strings.Contains(err.Error(), "because no session policy allows")):
				t.Errorf("ListUsers: want AccessDenied from the session policy, got %v", err)
			}
		})
	}
}

// TestSessionPolicyLimitsTheNextRole: a trust policy that names the caller's
// role does not grant past the session policy of the caller.
func TestSessionPolicyLimitsTheNextRole(t *testing.T) {
	e := newEnforcedSTS(t)
	caller := e.user("caller", allowStsAR)
	first := e.role("first", "", trustOf(trustStmt(`"sts:AssumeRole"`, awsPrincipal(callerARN), "")), allowAll)
	second := e.role("second", "", trustOf(trustStmt(`"sts:AssumeRole"`, awsPrincipal(first), "")), "")

	for policy, allowed := range map[string]bool{allowStsAR: true, allowGetRole: false} {
		creds, err := e.assume(caller, &awssts.AssumeRoleInput{RoleArn: aws.String(first), Policy: aws.String(policy)})
		wantAssume(t, err, true)

		_, err = e.assume(creds, &awssts.AssumeRoleInput{RoleArn: aws.String(second)})
		wantAssume(t, err, allowed)
	}
}

func TestSessionPolicyMalformed(t *testing.T) {
	e := newEnforcedSTS(t)
	caller := e.user("caller", allowStsAR)
	roleARN := e.role("admin", "", trustOf(trustStmt(`"sts:AssumeRole"`, awsPrincipal(callerARN), "")), "")

	_, err := e.assume(caller, &awssts.AssumeRoleInput{RoleArn: aws.String(roleARN), Policy: aws.String("{")})
	if got := errCode(err); got != "MalformedPolicyDocument" {
		t.Errorf("error code %q, want MalformedPolicyDocument", got)
	}
}
