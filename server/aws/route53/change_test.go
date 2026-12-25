package route53_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsr53 "github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestChangeSubmittedAtFollowsClock: every ChangeInfo's SubmittedAt is the
// provider clock time, for a mutating call and for GetChange.
func TestChangeSubmittedAtFollowsClock(t *testing.T) {
	want := time.Date(2021, 6, 1, 12, 0, 0, 0, time.UTC)
	fc := config.NewFakeClock(want)

	cloud := cloudemu.NewAWS(config.WithClock(fc))
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{Route53: cloud.Route53}))
	t.Cleanup(ts.Close)

	client := awsr53.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""))
	ctx := context.Background()

	created, err := client.CreateHostedZone(ctx, &awsr53.CreateHostedZoneInput{
		Name: aws.String("clock.example."), CallerReference: aws.String("clock-1"),
	})
	if err != nil {
		t.Fatalf("CreateHostedZone: %v", err)
	}

	check := func(op string, c *r53types.ChangeInfo) {
		t.Helper()

		if got := aws.ToTime(c.SubmittedAt); !got.Equal(want) {
			t.Fatalf("%s SubmittedAt = %v, want %v", op, got, want)
		}
	}

	check("CreateHostedZone", created.ChangeInfo)

	fc.Advance(time.Hour)
	want = want.Add(time.Hour)

	changed, err := client.ChangeResourceRecordSets(ctx, &awsr53.ChangeResourceRecordSetsInput{
		HostedZoneId: created.HostedZone.Id,
		ChangeBatch: &r53types.ChangeBatch{Changes: []r53types.Change{{
			Action: r53types.ChangeActionCreate,
			ResourceRecordSet: &r53types.ResourceRecordSet{
				Name: aws.String("www.clock.example."), Type: r53types.RRTypeA, TTL: aws.Int64(60),
				ResourceRecords: []r53types.ResourceRecord{{Value: aws.String("192.0.2.1")}},
			},
		}}},
	})
	if err != nil {
		t.Fatalf("ChangeResourceRecordSets: %v", err)
	}

	check("ChangeResourceRecordSets", changed.ChangeInfo)

	got, err := client.GetChange(ctx, &awsr53.GetChangeInput{Id: changed.ChangeInfo.Id})
	if err != nil {
		t.Fatalf("GetChange: %v", err)
	}

	check("GetChange", got.ChangeInfo)

	if aws.ToString(got.ChangeInfo.Id) != aws.ToString(changed.ChangeInfo.Id) || got.ChangeInfo.Status != r53types.ChangeStatusInsync {
		t.Fatalf("GetChange = %s %s, want %s INSYNC", aws.ToString(got.ChangeInfo.Id), got.ChangeInfo.Status,
			aws.ToString(changed.ChangeInfo.Id))
	}
}
