package cloudfront_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudfront"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

func withBehavior(extra string) string {
	return sampleConfig + extra
}

func TestDistributionTargetOriginMustExist(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	defaultMissing := withBehavior(`<DefaultCacheBehavior><TargetOriginId>nope</TargetOriginId></DefaultCacheBehavior>`)
	_, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(defaultMissing)})
	wantErr(t, err, driver.ErrNoSuchOrigin)

	orderedMissing := withBehavior(`<DefaultCacheBehavior><TargetOriginId>o1</TargetOriginId></DefaultCacheBehavior>` +
		`<CacheBehaviors><Quantity>1</Quantity><Items><CacheBehavior><PathPattern>/x</PathPattern>` +
		`<TargetOriginId>nope</TargetOriginId></CacheBehavior></Items></CacheBehaviors>`)
	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(orderedMissing)})
	wantErr(t, err, driver.ErrNoSuchOrigin)

	ok := withBehavior(`<DefaultCacheBehavior><TargetOriginId>o1</TargetOriginId></DefaultCacheBehavior>`)
	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(ok)})
	requireNoError(t, err)
}

func TestDistributionQuantitiesMustMatch(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	cfg := strings.Replace(sampleConfig, "<Quantity>1</Quantity><Items><Origin>", "<Quantity>2</Quantity><Items><Origin>", 1)
	_, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(cfg)})
	wantErr(t, err, driver.ErrInconsistentQuantities)

	aliases := withBehavior(`<Aliases><Quantity>0</Quantity><Items><CNAME>a.example.com</CNAME></Items></Aliases>`)
	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(aliases)})
	wantErr(t, err, driver.ErrInconsistentQuantities)
}

func TestDistributionAliasUniqueAcrossDistributions(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	alias := func(ref string) []byte {
		cfg := strings.Replace(sampleConfig, "ref-1", ref, 1)

		return []byte(cfg + `<Aliases><Quantity>1</Quantity><Items><CNAME>www.example.com</CNAME></Items></Aliases>`)
	}

	first, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "r1", ConfigXML: alias("r1")})
	requireNoError(t, err)

	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "r2", ConfigXML: alias("r2")})
	wantErr(t, err, driver.ErrCNAMEAlreadyExists)

	upper := strings.Replace(string(alias("r3")), "www.example.com", "WWW.Example.COM", 1)
	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "r3", ConfigXML: []byte(upper)})
	wantErr(t, err, driver.ErrCNAMEAlreadyExists)

	_, err = m.UpdateDistribution(ctx, &driver.UpdateDistributionInput{
		ID: first.ID, IfMatch: first.ETag, CallerReference: "r1", ConfigXML: alias("r1"),
	})
	requireNoError(t, err)
}

func TestDistributionAndInvalidationSettleUnderAsync(t *testing.T) {
	ctx := context.Background()
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := cloudfront.New(config.NewOptions(config.WithClock(clock), config.WithAsyncSettle()))

	dist, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", Enabled: true, ConfigXML: []byte(sampleConfig)})
	requireNoError(t, err)

	if dist.Status != driver.StatusInProgress {
		t.Fatalf("status at create = %q, want InProgress", dist.Status)
	}

	inv, err := m.CreateInvalidation(ctx, dist.ID, &driver.CreateInvalidationInput{CallerReference: "i", Paths: []string{"/*"}})
	requireNoError(t, err)

	if inv.Status != driver.InvalidationInProgress {
		t.Errorf("invalidation at create = %q, want InProgress", inv.Status)
	}

	clock.Advance(time.Minute)

	got, err := m.GetDistribution(ctx, dist.ID)
	requireNoError(t, err)

	if got.Status != driver.StatusDeployed {
		t.Errorf("status after settle = %q, want Deployed", got.Status)
	}

	list, err := m.ListInvalidations(ctx, dist.ID)
	requireNoError(t, err)

	if list[0].Status != driver.InvalidationCompleted {
		t.Errorf("invalidation after settle = %q, want Completed", list[0].Status)
	}

	upd, err := m.UpdateDistribution(ctx, &driver.UpdateDistributionInput{
		ID: dist.ID, IfMatch: got.ETag, CallerReference: "ref-1", ConfigXML: []byte(sampleConfig),
	})
	requireNoError(t, err)

	if upd.Status != driver.StatusInProgress {
		t.Errorf("status after update = %q, want InProgress", upd.Status)
	}
}

func TestDistributionStatusDeployedWithoutAsync(t *testing.T) {
	dist := createSample(t, newMock(), "ref-1", true)

	if dist.Status != driver.StatusDeployed {
		t.Errorf("status = %q, want Deployed", dist.Status)
	}
}
