package cloudfront_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudfront"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

const (
	cachingOptimizedID = "658327ea-f89d-4fab-a63d-7e88639e58f6"
	cacheConfigXML     = "<Name>c</Name><MinTTL>0</MinTTL>"
)

func policyInput(name string) *driver.PolicyInput {
	return &driver.PolicyInput{Name: name, Comment: "c", ConfigXML: []byte("<Name>" + name + "</Name>")}
}

func behaviorConfig(ref string) []byte {
	return []byte(strings.Replace(sampleConfig, "<PriceClass>",
		"<DefaultCacheBehavior>"+ref+"</DefaultCacheBehavior><PriceClass>", 1))
}

func TestPolicyKindsAreIsolated(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	cp, err := m.CreateCachePolicy(ctx, policyInput("same"))
	if err != nil {
		t.Fatal(err)
	}

	// The same name is fine in another kind, and ids do not cross kinds.
	if _, err = m.CreateOriginRequestPolicy(ctx, policyInput("same")); err != nil {
		t.Errorf("same name in another kind: %v", err)
	}

	if _, err = m.GetOriginRequestPolicy(ctx, cp.ID); !errors.Is(err, driver.ErrNoSuchOriginRequestPolicy) {
		t.Errorf("cache id as origin request policy = %v", err)
	}

	if _, err = m.GetResponseHeadersPolicy(ctx, cp.ID); !errors.Is(err, driver.ErrNoSuchResponseHeadersPolicy) {
		t.Errorf("cache id as response headers policy = %v", err)
	}

	if _, err = m.CreateCachePolicy(ctx, policyInput("same")); !errors.Is(err, driver.ErrCachePolicyAlreadyExists) {
		t.Errorf("duplicate = %v", err)
	}

	if _, err = m.CreateCachePolicy(ctx, &driver.PolicyInput{}); !errors.Is(err, driver.ErrInvalidArgument) {
		t.Errorf("empty name = %v", err)
	}
}

func TestPolicyListFiltersAndPages(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	for _, n := range []string{"a", "b", "c"} {
		if _, err := m.CreateResponseHeadersPolicy(ctx, policyInput(n)); err != nil {
			t.Fatal(err)
		}
	}

	custom, next, err := m.ListResponseHeadersPolicies(ctx, driver.PolicyTypeCustom, "", 2)
	if err != nil || len(custom) != 2 || next != custom[1].ID || custom[0].Name != "a" {
		t.Fatalf("custom page 1: %v %v next=%q", err, custom, next)
	}

	rest, next, err := m.ListResponseHeadersPolicies(ctx, driver.PolicyTypeCustom, next, 2)
	if err != nil || len(rest) != 1 || next != "" || rest[0].Name != "c" {
		t.Fatalf("custom page 2: %v %v next=%q", err, rest, next)
	}

	managed, _, err := m.ListResponseHeadersPolicies(ctx, driver.PolicyTypeManaged, "", 100)
	if err != nil || len(managed) != 5 {
		t.Fatalf("managed = %d, %v", len(managed), err)
	}

	for i := range managed {
		if !managed[i].Managed || managed[i].Kind != driver.PolicyKindResponseHeaders {
			t.Errorf("managed[%d] = %+v", i, managed[i])
		}
	}

	all, _, err := m.ListResponseHeadersPolicies(ctx, "", "", 100)
	if err != nil || len(all) != 8 || !all[0].Managed || all[7].Managed {
		t.Fatalf("all = %d, %v (managed first, then custom)", len(all), err)
	}

	if _, _, err = m.ListResponseHeadersPolicies(ctx, "other", "", 10); !errors.Is(err, driver.ErrInvalidArgument) {
		t.Errorf("bad type = %v", err)
	}

	if _, _, err = m.ListResponseHeadersPolicies(ctx, "", "", 0); !errors.Is(err, driver.ErrInvalidArgument) {
		t.Errorf("zero MaxItems = %v", err)
	}
}

func TestManagedPolicyIsReadOnly(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	p, err := m.GetCachePolicy(ctx, cachingOptimizedID)
	if err != nil || !p.Managed || p.Name != "Managed-CachingOptimized" || p.ETag == "" {
		t.Fatalf("managed get: %v %+v", err, p)
	}

	if _, err = m.UpdateCachePolicy(ctx, p.ID, p.ETag, policyInput("x")); !errors.Is(err, driver.ErrIllegalUpdate) {
		t.Errorf("update managed = %v", err)
	}

	if err = m.DeleteCachePolicy(ctx, p.ID, p.ETag); !errors.Is(err, driver.ErrIllegalDelete) {
		t.Errorf("delete managed = %v", err)
	}

	if _, err = m.CreateCachePolicy(ctx, policyInput("Managed-CachingOptimized")); !errors.Is(err, driver.ErrCachePolicyAlreadyExists) {
		t.Errorf("managed name reuse = %v", err)
	}
}

func TestPolicyReferencesFromDistributions(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	p, err := m.CreateCachePolicy(ctx, policyInput("ref"))
	if err != nil {
		t.Fatal(err)
	}

	missing := behaviorConfig("<CachePolicyId>nope</CachePolicyId>")
	if _, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "r0", ConfigXML: missing}); !errors.Is(err, driver.ErrNoSuchCachePolicy) {
		t.Fatalf("unknown cache policy = %v", err)
	}

	managedRef := behaviorConfig("<CachePolicyId>" + cachingOptimizedID + "</CachePolicyId>")
	if _, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "r1", ConfigXML: managedRef}); err != nil {
		t.Fatalf("managed reference: %v", err)
	}

	// An id inside a comment is not a reference.
	commented := behaviorConfig("<!-- <CachePolicyId>" + p.ID + "</CachePolicyId> -->")
	if _, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "r2", ConfigXML: commented}); err != nil {
		t.Fatal(err)
	}

	if err = m.DeleteCachePolicy(ctx, p.ID, p.ETag); err != nil {
		t.Fatalf("delete with only a commented reference = %v", err)
	}

	q, err := m.CreateCachePolicy(ctx, policyInput("padded"))
	if err != nil {
		t.Fatal(err)
	}

	padded := behaviorConfig("<CachePolicyId>\n " + q.ID + " \n</CachePolicyId>")
	if _, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "r3", ConfigXML: padded}); err != nil {
		t.Fatal(err)
	}

	if err = m.DeleteCachePolicy(ctx, q.ID, q.ETag); !errors.Is(err, driver.ErrCachePolicyInUse) {
		t.Fatalf("delete with padded reference = %v, want ErrCachePolicyInUse", err)
	}
}

func TestPolicySnapshotRestore(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	p, err := m.CreateCachePolicy(ctx, &driver.PolicyInput{Name: "snap", Comment: "c", ConfigXML: []byte(cacheConfigXML)})
	if err != nil {
		t.Fatal(err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := cloudfront.New(config.NewOptions())
	if err = restored.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := restored.GetCachePolicy(ctx, p.ID)
	if err != nil || got.ETag != p.ETag || got.Name != "snap" || string(got.ConfigXML) != cacheConfigXML {
		t.Fatalf("restored policy: %v %+v", err, got)
	}

	if _, err = restored.GetCachePolicy(ctx, cachingOptimizedID); err != nil {
		t.Errorf("managed policy missing after restore: %v", err)
	}
}
