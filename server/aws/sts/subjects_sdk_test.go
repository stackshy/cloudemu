package sts_test

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSDKMissingNamesGetDefaults: a request without a role, session or user
// name still gets credentials, under fixed names.
func TestSDKMissingNamesGetDefaults(t *testing.T) {
	ts := newServer(t, awsserver.Drivers{STS: cloudemu.NewAWS().STS, AccountID: testAccountID, Region: testRegion})
	client := stsClient(t, ts.URL)
	empty := aws.String("")

	want := func(op string, arn *string, suffix string) {
		t.Helper()

		if !strings.HasSuffix(aws.ToString(arn), suffix) {
			t.Errorf("%s = %s, want ...%s", op, aws.ToString(arn), suffix)
		}
	}

	role, err := client.AssumeRole(t.Context(), &awssts.AssumeRoleInput{RoleArn: empty, RoleSessionName: empty})
	if err != nil {
		t.Fatal(err)
	}

	want("AssumeRole", role.AssumedRoleUser.Arn, ":assumed-role/cloudemu-role/cloudemu-session")

	path := aws.String("arn:aws:iam::123456789012:role/team/deploy/")

	role, err = client.AssumeRole(t.Context(), &awssts.AssumeRoleInput{RoleArn: path, RoleSessionName: aws.String("s")})
	if err != nil {
		t.Fatal(err)
	}

	want("AssumeRole with a path", role.AssumedRoleUser.Arn, ":assumed-role/deploy/s")

	web, err := client.AssumeRoleWithWebIdentity(t.Context(), &awssts.AssumeRoleWithWebIdentityInput{
		RoleArn: aws.String("arn:aws:iam::123456789012:role/"), RoleSessionName: empty, WebIdentityToken: aws.String("t"),
	})
	if err != nil {
		t.Fatal(err)
	}

	want("AssumeRoleWithWebIdentity", web.AssumedRoleUser.Arn, ":assumed-role/cloudemu-role/cloudemu-session")
	want("the web identity provider", web.Provider, "cloudemu.local")

	fed, err := client.GetFederationToken(t.Context(), &awssts.GetFederationTokenInput{Name: empty})
	if err != nil {
		t.Fatal(err)
	}

	want("GetFederationToken", fed.FederatedUser.Arn, ":federated-user/cloudemu-federated")
}
