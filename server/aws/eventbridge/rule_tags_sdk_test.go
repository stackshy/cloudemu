package eventbridge_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awseb "github.com/aws/aws-sdk-go-v2/service/eventbridge"
	ebtypes "github.com/aws/aws-sdk-go-v2/service/eventbridge/types"
)

func TestSDKPutRuleTags(t *testing.T) {
	c := newEBClientWithIdentity(t)

	rule, err := c.PutRule(t.Context(), &awseb.PutRuleInput{
		Name: aws.String("tagged"), ScheduleExpression: aws.String("rate(5 minutes)"),
		Tags: []ebtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	})
	if err != nil {
		t.Fatalf("PutRule: %v", err)
	}

	out, err := c.ListTagsForResource(t.Context(), &awseb.ListTagsForResourceInput{ResourceARN: rule.RuleArn})
	if err != nil {
		t.Fatalf("ListTagsForResource: %v", err)
	}

	if len(out.Tags) != 1 || aws.ToString(out.Tags[0].Value) != "prod" {
		t.Fatalf("tags = %+v, want env=prod", out.Tags)
	}
}
