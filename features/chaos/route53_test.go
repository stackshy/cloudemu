package chaos_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestSDKUpsertObservesChaos: a record batch is one ApplyRecordChanges call, a
// fault on it reaches a real Route 53 client that UPSERTs a record set, and the
// record set keeps its values. The change records still work through the chain.
func TestSDKUpsertObservesChaos(t *testing.T) {
	e := chaos.New(fakeClock())
	t.Cleanup(e.Stop)

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{Route53: cloudemu.NewAWS(config.WithInterceptors(e)).Route53}))
	t.Cleanup(ts.Close)

	client := route53.New(route53.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(ts.URL), RetryMaxAttempts: 1,
		Credentials: sdkconfig.AWS("", "", "t", "t", "").Credentials,
	})
	ctx := context.Background()

	zone, err := client.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
		Name: aws.String("up.test."), CallerReference: aws.String("ref"),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := client.GetChange(ctx, &route53.GetChangeInput{Id: zone.ChangeInfo.Id}); err != nil {
		t.Fatalf("GetChange: %v", err)
	}

	upsert := func(ip string) error {
		_, err := client.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
			HostedZoneId: zone.HostedZone.Id,
			ChangeBatch: &r53types.ChangeBatch{Changes: []r53types.Change{{
				Action: r53types.ChangeActionUpsert,
				ResourceRecordSet: &r53types.ResourceRecordSet{
					Name: aws.String("www.up.test."), Type: r53types.RRTypeA, TTL: aws.Int64(60),
					ResourceRecords: []r53types.ResourceRecord{{Value: aws.String(ip)}},
				},
			}}},
		})

		return err
	}

	if err := upsert("192.0.2.1"); err != nil {
		t.Fatalf("UPSERT without a fault: %v", err)
	}

	e.Apply(chaos.ProbabilisticFailure("dns", "ApplyRecordChanges", errors.New("boom"), 1, time.Hour))

	if err := upsert("192.0.2.2"); err == nil {
		t.Error("UPSERT succeeded with a certain dns/ApplyRecordChanges fault; want the fault")
	}

	sets, err := client.ListResourceRecordSets(ctx, &route53.ListResourceRecordSetsInput{
		HostedZoneId: zone.HostedZone.Id, StartRecordName: aws.String("www.up.test."), StartRecordType: r53types.RRTypeA,
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := aws.ToString(sets.ResourceRecordSets[0].ResourceRecords[0].Value); got != "192.0.2.1" {
		t.Errorf("record value after the faulted UPSERT = %s, want 192.0.2.1", got)
	}
}
