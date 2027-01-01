package cloudtrail_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsct "github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestLookupEventsNamesTheCaller: an event names the user, or the role session,
// whose key signed the call, and the Username filter finds it.
func TestLookupEventsNamesTheCaller(t *testing.T) {
	ctx := t.Context()
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	config := func(key, secret, token string) aws.Config {
		cfg := sdkconfig.AWS("", "us-east-1", key, secret, token)
		cfg.BaseEndpoint = aws.String(ts.URL)

		return cfg
	}

	if _, err := cloud.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "alice"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	key, err := cloud.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: "alice"})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	role, err := cloud.IAM.CreateRole(ctx, iamdriver.RoleConfig{Name: "deploy", AssumeRolePolicyDoc: `{"Version":"2012-10-17",` +
		`"Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"sts:AssumeRole"}]}`})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	alice := config(key.AccessKeyID, key.SecretAccessKey, "")

	session, err := awssts.NewFromConfig(alice).AssumeRole(ctx, &awssts.AssumeRoleInput{
		RoleArn: aws.String(role.ARN), RoleSessionName: aws.String("ci"),
	})
	if err != nil {
		t.Fatalf("AssumeRole: %v", err)
	}

	c := session.Credentials
	ci := config(aws.ToString(c.AccessKeyId), aws.ToString(c.SecretAccessKey), aws.ToString(c.SessionToken))

	for user, want := range map[string]struct {
		cfg    aws.Config
		record string
	}{
		"alice": {alice, `"type":"IAMUser"`},
		"ci":    {ci, `"type":"AssumedRole"`},
	} {
		if _, err := ec2.NewFromConfig(want.cfg).CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.0.0.0/16")}); err != nil {
			t.Fatalf("CreateVpc as %s: %v", user, err)
		}

		out, err := awsct.NewFromConfig(alice).LookupEvents(ctx, &awsct.LookupEventsInput{LookupAttributes: []cttypes.LookupAttribute{
			{AttributeKey: cttypes.LookupAttributeKeyUsername, AttributeValue: aws.String(user)},
		}})
		if err != nil {
			t.Fatalf("LookupEvents: %v", err)
		}

		ev := findEvent(out.Events, "CreateVpc")
		if ev == nil {
			t.Errorf("no CreateVpc event for the user %s", user)
			continue
		}

		if record := aws.ToString(ev.CloudTrailEvent); !strings.Contains(record, want.record) {
			t.Errorf("record of %s = %s, want %s", user, record, want.record)
		}
	}
}
