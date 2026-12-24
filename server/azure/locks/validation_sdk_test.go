package locks_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armlocks"
)

func TestLockLevelIsValidated(t *testing.T) {
	client, _ := newClient(t)
	ctx := context.Background()

	for _, level := range []armlocks.LockLevel{"", armlocks.LockLevelNotSpecified, "Nope"} {
		_, err := client.CreateOrUpdateAtSubscriptionLevel(ctx, "bad",
			armlocks.ManagementLockObject{Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(level)}}, nil)

		var re *azcore.ResponseError
		if !errors.As(err, &re) || re.StatusCode != http.StatusBadRequest {
			t.Fatalf("level %q: err = %v, want 400", level, err)
		}
	}

	if _, err := client.GetAtSubscriptionLevel(ctx, "bad", nil); err == nil {
		t.Fatal("a refused lock must not be stored")
	}

	got, err := client.CreateOrUpdateAtSubscriptionLevel(ctx, "ok",
		armlocks.ManagementLockObject{Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(armlocks.LockLevel("cannotdelete"))}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if *got.Properties.Level != armlocks.LockLevelCanNotDelete {
		t.Fatalf("level = %q, want the enum casing CanNotDelete", *got.Properties.Level)
	}

	_, err = client.CreateOrUpdateAtSubscriptionLevel(ctx, "a:b",
		armlocks.ManagementLockObject{Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(armlocks.LockLevelReadOnly)}}, nil)
	if err == nil {
		t.Fatal("a lock name with ':' must be refused")
	}
}

func TestLockListAtScopeFilter(t *testing.T) {
	client, ts := newClient(t)
	ctx := context.Background()

	ensureRG(t, ts, testSub, "rg1")

	lock := armlocks.ManagementLockObject{Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(armlocks.LockLevelCanNotDelete)}}

	if _, err := client.CreateOrUpdateAtSubscriptionLevel(ctx, "sublock", lock, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := client.CreateOrUpdateAtResourceGroupLevel(ctx, "rg1", "rglock", lock, nil); err != nil {
		t.Fatal(err)
	}

	names := func(filter *string) []string {
		var out []string

		pager := client.NewListAtResourceGroupLevelPager("rg1", &armlocks.ManagementLocksClientListAtResourceGroupLevelOptions{Filter: filter})
		for pager.More() {
			page, err := pager.NextPage(ctx)
			if err != nil {
				t.Fatal(err)
			}

			for _, l := range page.Value {
				out = append(out, *l.Name)
			}
		}

		return out
	}

	if got := names(nil); len(got) != 1 || got[0] != "rglock" {
		t.Fatalf("list without filter = %v, want [rglock]", got)
	}

	if got := names(to.Ptr("atScope()")); len(got) != 2 {
		t.Fatalf("list atScope() = %v, want the group and the subscription lock", got)
	}
}
