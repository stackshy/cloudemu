package cloudbilling

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/cloudbilling/driver"
)

func requireNoError(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertEqual(t *testing.T, got, want any) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func newAccount(t *testing.T, m *Mock, name string) (acct *driver.BillingAccount, id string) {
	t.Helper()

	acct, err := m.CreateBillingAccount(context.Background(), &driver.BillingAccount{
		DisplayName: name, MasterBillingAccount: driver.AccountsPrefix + SeedAccountID, CurrencyCode: "EUR",
	})
	requireNoError(t, err)

	return acct, strings.TrimPrefix(acct.Name, driver.AccountsPrefix)
}

func newBudget(t *testing.T, m *Mock, accountID string) (b *driver.Budget, id string) {
	t.Helper()

	b, err := m.CreateBudget(context.Background(), accountID, &driver.Budget{
		Name: "client name", Etag: "client etag", DisplayName: "b",
		Amount:         &driver.BudgetAmount{SpecifiedAmount: &driver.Money{CurrencyCode: "USD", Units: 100}},
		BudgetFilter:   json.RawMessage(`{"projects":["projects/1"]}`),
		ThresholdRules: []driver.ThresholdRule{{ThresholdPercent: 0.5}},
	})
	requireNoError(t, err)

	return b, b.Name[strings.LastIndex(b.Name, "/")+1:]
}

// TestCloudBillingSnapshot checks that a created account, its budget, the
// project link and the account id counter survive a snapshot restored into a
// fresh backend.
func TestCloudBillingSnapshot(t *testing.T) {
	ctx := context.Background()
	src := New()

	acct, id := newAccount(t, src, "sub")
	budget, budgetID := newBudget(t, src, id)

	link, err := src.UpdateProjectBillingInfo(ctx, "demo", acct.Name)
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	requireNoError(t, err)

	dst := New()
	requireNoError(t, dst.Restore(ctx, data))

	gotAcct, err := dst.GetBillingAccount(ctx, id)
	requireNoError(t, err)
	assertEqual(t, gotAcct, acct)

	gotBudget, err := dst.GetBudget(ctx, id, budgetID)
	requireNoError(t, err)
	assertEqual(t, gotBudget, budget)

	gotLink, err := dst.GetProjectBillingInfo(ctx, "demo")
	requireNoError(t, err)
	assertEqual(t, gotLink, link)

	if next, _ := newAccount(t, dst, "next"); next.Name == acct.Name {
		t.Fatalf("account id %s handed out twice: the counter was not restored", next.Name)
	}

	_, err = dst.GetBillingAccount(ctx, SeedAccountID)
	requireNoError(t, err)
}

func TestCloudBillingAccounts(t *testing.T) {
	ctx := context.Background()
	m := New()

	acct, id := newAccount(t, m, "sub")
	assertEqual(t, acct.Open, true)
	assertEqual(t, acct.CurrencyCode, "EUR")

	got, err := m.PatchBillingAccount(ctx, id, "renamed")
	requireNoError(t, err)
	assertEqual(t, got.DisplayName, "renamed")

	got, err = m.PatchBillingAccount(ctx, id, "")
	requireNoError(t, err)
	assertEqual(t, got.DisplayName, "renamed")

	all, err := m.ListBillingAccounts(ctx)
	requireNoError(t, err)
	assertEqual(t, len(all), 2)

	// A caller's copy is its own.
	all[0].DisplayName = "changed by the caller"
	got.DisplayName = "changed by the caller"

	again, err := m.ListBillingAccounts(ctx)
	requireNoError(t, err)

	for _, a := range again {
		if a.DisplayName == "changed by the caller" {
			t.Errorf("account %s shares memory with a caller", a.Name)
		}
	}
}

func TestCloudBillingProjectLinks(t *testing.T) {
	ctx := context.Background()
	m := New()
	seed := driver.AccountsPrefix + SeedAccountID

	got, err := m.GetProjectBillingInfo(ctx, "demo")
	requireNoError(t, err)
	assertEqual(t, got, &driver.ProjectBillingInfo{Name: "projects/demo/billingInfo", ProjectID: "demo"})

	if _, err = m.UpdateProjectBillingInfo(ctx, "demo", driver.AccountsPrefix+"missing"); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("link to a missing account: %v, want InvalidArgument", err)
	}

	for _, p := range []string{"zeta", "demo"} {
		got, err = m.UpdateProjectBillingInfo(ctx, p, seed)
		requireNoError(t, err)
		assertEqual(t, got.BillingEnabled, true)
	}

	linked, err := m.ListProjectBillingInfo(ctx, SeedAccountID)
	requireNoError(t, err)

	if len(linked) != 2 || linked[0].ProjectID != "demo" || linked[1].ProjectID != "zeta" {
		t.Fatalf("linked = %+v, want demo and zeta", linked)
	}

	got, err = m.UpdateProjectBillingInfo(ctx, "demo", "")
	requireNoError(t, err)
	assertEqual(t, got.BillingEnabled, false)

	linked, err = m.ListProjectBillingInfo(ctx, SeedAccountID)
	requireNoError(t, err)
	assertEqual(t, len(linked), 1)
}

func TestCloudBillingBudgets(t *testing.T) {
	ctx := context.Background()
	m := New()
	_, id := newAccount(t, m, "sub")
	b, budgetID := newBudget(t, m, id)

	if !strings.HasPrefix(b.Name, driver.AccountsPrefix+id+"/budgets/") || b.Etag == "client etag" {
		t.Fatalf("budget = %+v, want a server name and etag", b)
	}

	got, err := m.PatchBudget(ctx, id, budgetID, &driver.Budget{
		Name: "client name", DisplayName: "b2", OwnershipScope: "ALL_USERS",
		Amount:            &driver.BudgetAmount{LastPeriodAmount: json.RawMessage(`{}`)},
		BudgetFilter:      json.RawMessage(`{"projects":["projects/2"]}`),
		ThresholdRules:    []driver.ThresholdRule{{ThresholdPercent: 1}},
		NotificationsRule: json.RawMessage(`{"schemaVersion":"1.0"}`),
	})
	requireNoError(t, err)

	want := &driver.Budget{
		Name: b.Name, Etag: got.Etag, DisplayName: "b2", OwnershipScope: "ALL_USERS",
		Amount:            &driver.BudgetAmount{LastPeriodAmount: json.RawMessage(`{}`)},
		BudgetFilter:      json.RawMessage(`{"projects":["projects/2"]}`),
		ThresholdRules:    []driver.ThresholdRule{{ThresholdPercent: 1}},
		NotificationsRule: json.RawMessage(`{"schemaVersion":"1.0"}`),
	}
	assertEqual(t, got, want)

	if got.Etag == b.Etag {
		t.Error("a patch kept the etag")
	}

	// An empty patch changes only the etag, and a caller's copy is its own.
	got.ThresholdRules[0].ThresholdPercent = 9

	got, err = m.PatchBudget(ctx, id, budgetID, &driver.Budget{})
	requireNoError(t, err)

	want.Etag = got.Etag
	assertEqual(t, got, want)

	list, err := m.ListBudgets(ctx, id)
	requireNoError(t, err)
	assertEqual(t, list, []driver.Budget{*want})

	list, err = m.ListBudgets(ctx, SeedAccountID)
	requireNoError(t, err)
	assertEqual(t, len(list), 0)

	requireNoError(t, m.DeleteBudget(ctx, id, budgetID))

	if _, err = m.GetBudget(ctx, id, budgetID); !cerrors.IsNotFound(err) {
		t.Fatalf("get after delete: %v, want NotFound", err)
	}
}

func TestCloudBillingCatalog(t *testing.T) {
	ctx := context.Background()
	m := New()

	services, err := m.ListServices(ctx)
	requireNoError(t, err)

	for _, s := range services {
		skus, err := m.ListSkus(ctx, s.ServiceID)
		requireNoError(t, err)

		if len(skus) == 0 || !strings.HasPrefix(skus[0].Name, s.Name+"/skus/") {
			t.Errorf("SKUs of %s = %+v", s.Name, skus)
		}
	}
}

func TestCloudBillingMissing(t *testing.T) {
	ctx := context.Background()
	m := New()

	for name, call := range map[string]func() error{
		"GetBillingAccount":      func() error { _, err := m.GetBillingAccount(ctx, "x"); return err },
		"PatchBillingAccount":    func() error { _, err := m.PatchBillingAccount(ctx, "x", "n"); return err },
		"ListProjectBillingInfo": func() error { _, err := m.ListProjectBillingInfo(ctx, "x"); return err },
		"CreateBudget":           func() error { _, err := m.CreateBudget(ctx, "x", &driver.Budget{}); return err },
		"ListBudgets":            func() error { _, err := m.ListBudgets(ctx, "x"); return err },
		"PatchBudget":            func() error { _, err := m.PatchBudget(ctx, SeedAccountID, "x", &driver.Budget{}); return err },
		"DeleteBudget":           func() error { return m.DeleteBudget(ctx, SeedAccountID, "x") },
		"ListSkus":               func() error { _, err := m.ListSkus(ctx, "x"); return err },
	} {
		if err := call(); !cerrors.IsNotFound(err) {
			t.Errorf("%s: %v, want NotFound", name, err)
		}
	}
}

// TestCloudBillingConcurrentCreates checks that parallel creates never share
// an account id while snapshots are taken.
func TestCloudBillingConcurrentCreates(t *testing.T) {
	const creates = 20

	ctx := context.Background()
	m := New()

	var wg sync.WaitGroup

	for range creates {
		wg.Go(func() {
			acct, err := m.CreateBillingAccount(ctx, &driver.BillingAccount{DisplayName: "c"})
			if err != nil {
				t.Error(err)
				return
			}

			if _, err := m.CreateBudget(ctx, strings.TrimPrefix(acct.Name, driver.AccountsPrefix), &driver.Budget{}); err != nil {
				t.Error(err)
			}

			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Error(err)
			}
		})
	}

	wg.Wait()

	all, err := m.ListBillingAccounts(ctx)
	requireNoError(t, err)
	assertEqual(t, len(all), creates+1)
}
