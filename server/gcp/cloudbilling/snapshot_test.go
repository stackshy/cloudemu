package cloudbilling_test

import (
	"context"
	"net/http/httptest"
	"testing"

	billingbudgets "google.golang.org/api/billingbudgets/v1"
	"google.golang.org/api/cloudbilling/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// restoredURL saves the state of the provider behind first, restores it
// into a fresh provider and serves that one, the way a --persist restart
// does.
func restoredURL(t *testing.T, first snapshotter) string {
	t.Helper()

	ctx := context.Background()

	firstServices, err := first.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	ps, err := persisttest.Save(ctx, firstServices, persist.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	fresh := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	freshServices, err := fresh.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, freshServices, ps); err != nil {
		t.Fatalf("restore: %v", err)
	}

	ts := httptest.NewServer(gcpserver.NewFromProvider(fresh))
	t.Cleanup(ts.Close)

	return ts.URL
}

type snapshotter interface {
	SnapshotServices() (snapshot.Services, error)
}

// TestBillingSurvivesProviderRestore drives the real cloudbilling/v1 and
// billingbudgets/v1 clients: a sub-account, its budget and a project link
// made before a provider snapshot read back the same after the restore, and
// the next account gets a new id.
func TestBillingSurvivesProviderRestore(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP(config.WithGCPProjects("demo"))

	ts := httptest.NewServer(gcpserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	cb := newBillingService(t, ts.URL)

	acct, err := cb.BillingAccounts.Create(&cloudbilling.BillingAccount{
		DisplayName: "sub", MasterBillingAccount: seedAccount,
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create account: %v", err)
	}

	bb, err := billingbudgets.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	budget, err := bb.BillingAccounts.Budgets.Create(acct.Name, &billingbudgets.GoogleCloudBillingBudgetsV1Budget{
		DisplayName: "b",
		Amount: &billingbudgets.GoogleCloudBillingBudgetsV1BudgetAmount{
			SpecifiedAmount: &billingbudgets.GoogleTypeMoney{CurrencyCode: "USD", Units: 100},
		},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create budget: %v", err)
	}

	if _, err := cb.Projects.UpdateBillingInfo("projects/demo", &cloudbilling.ProjectBillingInfo{
		BillingAccountName: acct.Name,
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("link: %v", err)
	}

	url := restoredURL(t, p)
	rcb := newBillingService(t, url)

	got, err := rcb.BillingAccounts.Get(acct.Name).Context(ctx).Do()
	if err != nil || got.DisplayName != "sub" || got.MasterBillingAccount != seedAccount {
		t.Fatalf("account after restore = %+v, %v", got, err)
	}

	rbb, err := billingbudgets.NewService(ctx, option.WithEndpoint(url), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	gotBudget, err := rbb.BillingAccounts.Budgets.Get(budget.Name).Context(ctx).Do()
	if err != nil || gotBudget.Etag != budget.Etag || gotBudget.DisplayName != "b" {
		t.Fatalf("budget after restore = %+v, %v; want etag %s", gotBudget, err, budget.Etag)
	}

	info, err := rcb.Projects.GetBillingInfo("projects/demo").Context(ctx).Do()
	if err != nil || info.BillingAccountName != acct.Name || !info.BillingEnabled {
		t.Fatalf("billing info after restore = %+v, %v", info, err)
	}

	next, err := rcb.BillingAccounts.Create(&cloudbilling.BillingAccount{DisplayName: "next"}).Context(ctx).Do()
	if err != nil || next.Name == acct.Name {
		t.Fatalf("next account = %+v, %v; want a new id", next, err)
	}
}
