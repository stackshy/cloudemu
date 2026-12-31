package savingsplans_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/savingsplans"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
)

// callLog keeps the Savings Plans operations the interceptors see.
type callLog struct {
	mu  sync.Mutex
	ops []string
}

func (l *callLog) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if c.Service == "savingsplans" {
		l.mu.Lock()
		l.ops = append(l.ops, c.Operation)
		l.mu.Unlock()
	}

	return next(ctx)
}

// TestSavingsPlansInterceptors drives the real SDK against a provider with a
// recorder and the chaos engine: each request is one recorded driver call, and
// an outage of the service reaches the client as an error.
func TestSavingsPlansInterceptors(t *testing.T) {
	ctx := t.Context()
	log := &callLog{}
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	c := clientFor(t, cloudemu.NewAWS(config.WithInterceptors(log, engine)), "us-east-1")

	plan, err := c.CreateSavingsPlan(ctx, &savingsplans.CreateSavingsPlanInput{
		SavingsPlanOfferingId: aws.String(computeOfferingID), Commitment: aws.String("1.5"),
	})
	if err != nil {
		t.Fatalf("CreateSavingsPlan: %v", err)
	}

	arn := aws.String(describeOne(t, c, aws.ToString(plan.SavingsPlanId)))

	if _, err := c.TagResource(ctx, &savingsplans.TagResourceInput{ResourceArn: arn, Tags: map[string]string{"k": "v"}}); err != nil {
		t.Fatalf("TagResource: %v", err)
	}

	if _, err := c.DescribeSavingsPlanRates(ctx, &savingsplans.DescribeSavingsPlanRatesInput{SavingsPlanId: plan.SavingsPlanId}); err != nil {
		t.Fatalf("DescribeSavingsPlanRates: %v", err)
	}

	want := []string{"CreateSavingsPlan", "DescribeSavingsPlans", "TagResource", "DescribeSavingsPlanRates"}
	if !slices.Equal(log.ops, want) {
		t.Fatalf("interceptors saw %v, want %v", log.ops, want)
	}

	engine.Apply(chaos.ServiceOutage("savingsplans", time.Hour))

	if _, err := c.ListTagsForResource(ctx, &savingsplans.ListTagsForResourceInput{ResourceArn: arn},
		func(o *savingsplans.Options) { o.RetryMaxAttempts = 1 }); err == nil {
		t.Fatal("ListTagsForResource succeeded during an outage")
	}
}
