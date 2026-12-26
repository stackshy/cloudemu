package savingsplans_test

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/savingsplans"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// clientFor serves p and returns a real Savings Plans client signing with
// region.
func clientFor(t *testing.T, p *awsprovider.Provider, region string) *savingsplans.Client {
	t.Helper()

	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	return savingsplans.NewFromConfig(cfg, func(o *savingsplans.Options) { o.BaseEndpoint = aws.String(ts.URL) })
}

func describeOne(t *testing.T, c *savingsplans.Client, id string) string {
	t.Helper()

	out, err := c.DescribeSavingsPlans(context.Background(), &savingsplans.DescribeSavingsPlansInput{SavingsPlanIds: []string{id}})
	if err != nil {
		t.Fatalf("DescribeSavingsPlans: %v", err)
	}

	if len(out.SavingsPlans) != 1 {
		return ""
	}

	return aws.ToString(out.SavingsPlans[0].SavingsPlanArn)
}

// TestPlanSurvivesProviderRestore buys a plan, restores the provider into a
// fresh one the way a --persist restart does, and reads the plan back.
func TestPlanSurvivesProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAWS()

	out, err := clientFor(t, src, "us-east-1").CreateSavingsPlan(ctx, &savingsplans.CreateSavingsPlanInput{
		SavingsPlanOfferingId: aws.String(computeOfferingID), Commitment: aws.String("1.5"),
	})
	if err != nil {
		t.Fatalf("CreateSavingsPlan: %v", err)
	}

	id := aws.ToString(out.SavingsPlanId)

	srcServices, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(ctx, srcServices, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()
	dstServices, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, dstServices, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if arn := describeOne(t, clientFor(t, dst, "us-east-1"), id); arn == "" {
		t.Fatalf("plan %s not found after restore", id)
	}
}

// TestSavingsPlansCrossRegion reads a plan through a provider of another region
// that shares the account's global services, as the region mux builds it.
func TestSavingsPlansCrossRegion(t *testing.T) {
	ctx := context.Background()
	home := cloudemu.NewAWS()

	out, err := clientFor(t, home, "us-east-1").CreateSavingsPlan(ctx, &savingsplans.CreateSavingsPlanInput{
		SavingsPlanOfferingId: aws.String(computeOfferingID), Commitment: aws.String("1.5"),
	})
	if err != nil {
		t.Fatalf("CreateSavingsPlan: %v", err)
	}

	other := awsprovider.NewRegional(home.Globals(), config.WithRegion("eu-west-1"))

	id := aws.ToString(out.SavingsPlanId)
	if a, b := describeOne(t, clientFor(t, home, "us-east-1"), id), describeOne(t, clientFor(t, other, "eu-west-1"), id); a == "" || a != b {
		t.Fatalf("plan ARN in us-east-1 %q, in eu-west-1 %q", a, b)
	}
}
