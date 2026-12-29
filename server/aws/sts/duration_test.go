package sts_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"
)

// TestSessionDurationBounds: STS refuses a DurationSeconds out of its range.
func TestSessionDurationBounds(t *testing.T) {
	e := newEnforcedSTS(t)
	caller := e.user("caller", allowStsAR)
	roleARN := e.role("admin", "", trustOf(trustStmt(`"sts:AssumeRole"`, awsPrincipal(callerARN), "")), "")

	for seconds, want := range map[int32]string{
		0: "ValidationError", 60: "ValidationError", 899: "ValidationError", 43201: "ValidationError", 900: "", 43200: "",
	} {
		_, err := e.assume(caller, &awssts.AssumeRoleInput{RoleArn: aws.String(roleARN), DurationSeconds: aws.Int32(seconds)})
		if got := errCode(err); got != want || want == "" && err != nil {
			t.Errorf("AssumeRole for %d seconds: %v, want error code %q", seconds, err, want)
		}
	}

	_, err := e.sts(caller).GetSessionToken(t.Context(), &awssts.GetSessionTokenInput{DurationSeconds: aws.Int32(60)})
	if got := errCode(err); got != "ValidationError" {
		t.Errorf("GetSessionToken for 60 seconds: %v, want ValidationError", err)
	}
}
