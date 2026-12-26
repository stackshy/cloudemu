package azure

import (
	"context"
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// asMember returns the member behind a Provider field, or nil.
func asMember(f reflect.Value) scope.Member {
	if f.Kind() != reflect.Pointer || f.IsNil() || !f.CanInterface() {
		return nil
	}

	m, _ := f.Interface().(scope.Member)

	return m
}

// TestGuardAzureMembersRegistered: every service of the Provider that keeps
// resources in resource groups is in the member table. Without it, its
// resources outlive their group and are missing from the group's list.
func TestGuardAzureMembersRegistered(t *testing.T) {
	p := New()
	inTable := map[reflect.Type]bool{}

	if _, err := p.ResourceGroups.ListResourceGroups(t.Context(), "nope"); cerrors.ReasonOf(err) != driver.ReasonNotFound {
		t.Errorf("the group store does not ask Provider.Subscriptions which subscriptions exist: %v", err)
	}

	for _, m := range p.members() {
		inTable[reflect.TypeOf(m.Member)] = true

		if m.list == nil {
			t.Errorf("%T does not say how its resources are listed", m.Member)
		}
	}

	// The storage account goes with its queues and tables, which are the same
	// types as Service Bus and the table store.
	inTable[reflect.TypeOf(p.BlobStorage.Mock)] = inTable[reflect.TypeFor[storageMember]()]

	v := reflect.ValueOf(p).Elem()
	for i := range v.NumField() {
		f := v.Field(i)
		if asMember(f) == nil {
			continue
		}

		mock := f.Elem().FieldByName("Mock")
		if !mock.IsValid() {
			mock = f
		}

		if !inTable[mock.Type()] {
			t.Errorf("Provider.%s has Holds and Purge and is not in members()", v.Type().Field(i).Name)
		}
	}
}

// A resource group lives in a subscription, so every resource goes through the
// subscription check of its group.
func TestGroupsNeedASubscription(t *testing.T) {
	p := New()
	body := map[string]any{"location": "eastus"}

	_, err := p.ResourceGroups.CreateOrUpdateResourceGroup(t.Context(), "nope", "rg", body)
	if cerrors.ReasonOf(err) != driver.ReasonNotFound {
		t.Errorf("create in an unknown subscription: %v, want %s", err, driver.ReasonNotFound)
	}

	if _, err := p.Subscriptions.CreateSubscription(t.Context(), "nope"); err != nil {
		t.Fatal(err)
	}

	if _, err := p.ResourceGroups.CreateOrUpdateResourceGroup(t.Context(), "nope", "rg", body); err != nil {
		t.Errorf("create after the subscription was added: %v", err)
	}
}

// TestMemberPhases: compute lets go of NICs and disks before the network users
// go, and those go before the network.
func TestMemberPhases(t *testing.T) {
	p := New()

	for name, tc := range map[string]struct {
		member any
		want   int
	}{
		"VirtualMachines": {p.VirtualMachines.Mock, scope.PurgePhaseCompute},
		"LB":              {p.LB.Mock, scope.PurgePhaseNetworkUsers},
		"AppGateway":      {p.AppGateway.Mock, scope.PurgePhaseNetworkUsers},
		"Firewall":        {p.Firewall.Mock, scope.PurgePhaseNetworkUsers},
		"Bastion":         {p.Bastion.Mock, scope.PurgePhaseNetworkUsers},
		"FrontDoor":       {p.FrontDoor.Mock, scope.PurgePhaseNetworkUsers},
		"VNet":            {p.VNet.Mock, scope.PurgePhaseNetwork},
		"PrivateDNS":      {p.PrivateDNS.Mock, scope.PurgePhaseNetwork},
	} {
		ph, ok := tc.member.(scope.PurgePhaser)
		if !ok || ph.PurgePhase() != tc.want {
			t.Errorf("%s is not purged in phase %d", name, tc.want)
		}
	}
}

// TestEmptyGroupHoldsNothing: no service claims a resource in a group that was
// never used, and purging it is no error.
func TestEmptyGroupHoldsNothing(t *testing.T) {
	p := New()
	in := scope.Scope{Subscription: p.SubscriptionID, ResourceGroup: "never-used"}

	for _, m := range p.members() {
		if id, err := m.Holds(context.Background(), in); err != nil || id != "" {
			t.Errorf("%T holds %q, %v", m.Member, id, err)
		}

		if err := m.Purge(context.Background(), in); err != nil {
			t.Errorf("%T purge: %v", m.Member, err)
		}
	}
}
