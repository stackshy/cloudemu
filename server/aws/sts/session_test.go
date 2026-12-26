package sts_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/server/aws/sts"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestASIAAfterRestore assumes a role, restores the provider into a fresh one
// the way a --persist restart does, and signs with the temporary credentials
// in a second region.
func TestASIAAfterRestore(t *testing.T) {
	ctx := t.Context()
	src := newEnforcedSTS(t)
	caller := src.user("caller", allowStsAR)
	roleArn := src.role("deploy", "/", trustOf(trustStmt(`"sts:AssumeRole"`, awsPrincipal(callerARN), "")), "")

	creds, err := src.assume(caller, &awssts.AssumeRoleInput{RoleArn: aws.String(roleArn)})
	if err != nil {
		t.Fatalf("AssumeRole: %v", err)
	}

	dst := cloudemu.NewAWS(config.WithEnforceAuth())
	if err := snapshottest.Copy(ctx, src.cloud, dst); err != nil {
		t.Fatal(err)
	}

	west := awsprovider.NewRegional(dst.Globals(), config.WithEnforceAuth(), config.WithRegion("eu-west-1"))
	restored := &enforcedSTS{t: t, url: newServer(t, awsserver.DriversFrom(west)).URL, cloud: west}

	id, err := restored.sts(creds).GetCallerIdentity(ctx, &awssts.GetCallerIdentityInput{})
	if err != nil {
		t.Fatalf("GetCallerIdentity after the restore: %v", err)
	}

	before, err := src.sts(creds).GetCallerIdentity(ctx, &awssts.GetCallerIdentityInput{})
	if err != nil {
		t.Fatal(err)
	}

	if aws.ToString(id.Arn) != aws.ToString(before.Arn) || aws.ToString(id.UserId) != aws.ToString(before.UserId) {
		t.Errorf("caller after the restore = %s %s, want %s %s",
			aws.ToString(id.Arn), aws.ToString(id.UserId), aws.ToString(before.Arn), aws.ToString(before.UserId))
	}

	creds.SecretAccessKey = "not-the-secret"

	_, err = restored.sts(creds).GetCallerIdentity(ctx, &awssts.GetCallerIdentityInput{})
	if got := errCode(err); got != "SignatureDoesNotMatch" {
		t.Errorf("wrong secret after the restore: %v, want SignatureDoesNotMatch", err)
	}
}

// TestForbids checks which STS and IAM operations a temporary credential may
// never call.
func TestForbids(t *testing.T) {
	for _, c := range []struct {
		kind   iamdriver.SessionKind
		action string
		want   bool
	}{
		{iamdriver.SessionNone, "sts:GetFederationToken", false},
		{iamdriver.SessionRole, "sts:GetSessionToken", true},
		{iamdriver.SessionRole, "sts:getfederationtoken", true},
		{iamdriver.SessionRole, "iam:ListUsers", false},
		{iamdriver.SessionUser, "iam:ListUsers", true},
		{iamdriver.SessionUser, "sts:AssumeRole", false},
		{iamdriver.SessionUser, "sts:GetFederationToken", true},
		{iamdriver.SessionFederation, "sts:AssumeRole", true},
		{iamdriver.SessionFederation, "sts:GetCallerIdentity", false},
		{iamdriver.SessionFederation, "s3:GetObject", false},
	} {
		if got := sts.Forbids(c.kind, c.action); got != c.want {
			t.Errorf("Forbids(%q, %s) = %v, want %v", c.kind, c.action, got, c.want)
		}
	}
}
