package sts_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"
)

// TestInactiveAccessKeyIsRefused: under EnforceAuth a key that was set to
// Inactive is refused as an unknown one, until it is Active again.
func TestInactiveAccessKeyIsRefused(t *testing.T) {
	e := newEnforcedSTS(t)
	admin, caller := e.user("admin", ""), e.user("caller", "")

	set := func(status iamtypes.StatusType) {
		t.Helper()

		_, err := e.iam(admin).UpdateAccessKey(t.Context(), &awsiam.UpdateAccessKeyInput{
			UserName: aws.String("caller"), AccessKeyId: aws.String(caller.AccessKeyID), Status: status,
		})
		if err != nil {
			t.Fatalf("UpdateAccessKey %s: %v", status, err)
		}
	}
	whoami := func() string {
		_, err := e.sts(caller).GetCallerIdentity(t.Context(), &awssts.GetCallerIdentityInput{})
		if err != nil && errCode(err) == "" {
			t.Fatalf("GetCallerIdentity: %v", err)
		}

		return errCode(err)
	}

	set(iamtypes.StatusTypeInactive)

	if got := whoami(); got != "InvalidClientTokenId" {
		t.Errorf("Inactive key: error code %q, want InvalidClientTokenId", got)
	}

	set(iamtypes.StatusTypeActive)

	if got := whoami(); got != "" {
		t.Errorf("key set back to Active: error code %q", got)
	}
}
