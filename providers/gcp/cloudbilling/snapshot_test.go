package cloudbilling

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestCloudBillingSnapshot checks that a created account, its budget, the
// project link and the account id counter survive a snapshot restored into a
// fresh backend.
func TestCloudBillingSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New()

	acct := src.CreateAccount(&BillingAccount{DisplayName: "sub", MasterBillingAccount: AccountsPrefix + SeedAccountID})
	id := acct.Name[len(AccountsPrefix):]

	budget, err := src.CreateBudget(id, &Budget{
		DisplayName: "b", Amount: &BudgetAmount{SpecifiedAmount: &Money{CurrencyCode: "USD", Units: 100}},
	})
	if err != nil {
		t.Fatalf("create budget: %v", err)
	}

	link, err := src.UpdateBillingInfo("demo", acct.Name)
	if err != nil {
		t.Fatalf("link: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := New()
	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("restore: %v", err)
	}

	gotAcct, err := dst.GetAccount(id)
	if err != nil || !reflect.DeepEqual(gotAcct, acct) {
		t.Fatalf("account after restore = %+v, %v; want %+v", gotAcct, err, acct)
	}

	budgetID := budget.Name[len(acct.Name+"/budgets/"):]

	gotBudget, err := dst.GetBudget(id, budgetID)
	if err != nil || !reflect.DeepEqual(gotBudget, budget) {
		t.Fatalf("budget after restore = %+v, %v; want %+v", gotBudget, err, budget)
	}

	if got := dst.GetBillingInfo("demo"); !reflect.DeepEqual(got, link) {
		t.Fatalf("billing info after restore = %+v, want %+v", got, link)
	}

	if next := dst.CreateAccount(&BillingAccount{DisplayName: "next"}); next.Name == acct.Name {
		t.Fatalf("account id %s handed out twice: the counter was not restored", next.Name)
	}

	if _, err := dst.GetAccount(SeedAccountID); err != nil {
		t.Fatalf("seed account after restore: %v", err)
	}
}

// TestCloudBillingLinkNeedsAccount checks the link and budget rules.
func TestCloudBillingLinkNeedsAccount(t *testing.T) {
	m := New()

	if _, err := m.UpdateBillingInfo("demo", AccountsPrefix+"missing"); err == nil {
		t.Fatal("link to a missing account succeeded")
	}

	if _, err := m.CreateBudget("missing", &Budget{}); err == nil {
		t.Fatal("budget on a missing account succeeded")
	}

	if got := m.GetBillingInfo("demo"); got.BillingEnabled || got.Name != "projects/demo/billingInfo" {
		t.Fatalf("unlinked project = %+v, want a disabled record", got)
	}

	if _, err := m.UpdateBillingInfo("demo", AccountsPrefix+SeedAccountID); err != nil {
		t.Fatal(err)
	}

	linked, err := m.LinkedProjects(SeedAccountID)
	if err != nil || len(linked) != 1 || !linked[0].BillingEnabled {
		t.Fatalf("linked = %+v, %v", linked, err)
	}
}
