package virtualmachines_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

func putReservation(
	ctx context.Context, c *armcompute.CapacityReservationsClient, group, name string, capacity int64, zones ...string,
) (armcompute.CapacityReservationsClientCreateOrUpdateResponse, error) {
	res := armcompute.CapacityReservation{
		Location: to.Ptr("eastus"),
		SKU:      &armcompute.SKU{Name: to.Ptr("Standard_D2s_v3"), Capacity: to.Ptr(capacity)},
	}
	for _, z := range zones {
		res.Zones = append(res.Zones, to.Ptr(z))
	}

	poller, err := c.BeginCreateOrUpdate(ctx, "rg-1", group, name, res, nil)
	if err != nil {
		return armcompute.CapacityReservationsClientCreateOrUpdateResponse{}, err
	}

	return poller.PollUntilDone(ctx, pollFast())
}

func TestSDKCapacityReservationLifecycle(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	opts := sdkClientOptions(ts)

	groups, _ := armcompute.NewCapacityReservationGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	reservations, _ := armcompute.NewCapacityReservationsClient(ppgSub, sdkconfig.AzureCredential(), opts)

	created, err := groups.CreateOrUpdate(ctx, "rg-1", "crg-1", armcompute.CapacityReservationGroup{
		Location: to.Ptr("eastus"), Zones: []*string{to.Ptr("1"), to.Ptr("2")},
		Tags: map[string]*string{"env": to.Ptr("a")},
	}, nil)
	if err != nil || *created.ID != "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/capacityReservationGroups/crg-1" {
		t.Fatalf("create group = %+v, %v", created.CapacityReservationGroup, err)
	}

	res, err := putReservation(ctx, reservations, "crg-1", "cr-1", 2, "2")
	if err != nil {
		t.Fatalf("create reservation: %v", err)
	}

	if *res.SKU.Capacity != 2 || *res.Zones[0] != "2" || *res.Properties.ProvisioningState != "Succeeded" ||
		res.Properties.ReservationID == nil || res.Properties.TimeCreated == nil {
		t.Fatalf("reservation = %+v", res.CapacityReservation)
	}

	got, err := groups.Get(ctx, "rg-1", "crg-1", &armcompute.CapacityReservationGroupsClientGetOptions{
		Expand: to.Ptr(armcompute.CapacityReservationGroupInstanceViewTypesInstanceView),
	})
	if err != nil || len(got.Properties.CapacityReservations) != 1 || *got.Properties.CapacityReservations[0].ID != *res.ID ||
		len(got.Properties.InstanceView.CapacityReservations) != 1 {
		t.Fatalf("group = %+v, %v", got.Properties, err)
	}

	upd, err := reservations.BeginUpdate(ctx, "rg-1", "crg-1", "cr-1", armcompute.CapacityReservationUpdate{
		SKU: &armcompute.SKU{Capacity: to.Ptr[int64](5)}, Tags: map[string]*string{"env": to.Ptr("b")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	after, err := upd.PollUntilDone(ctx, pollFast())
	if err != nil || *after.SKU.Capacity != 5 || *after.SKU.Name != "Standard_D2s_v3" || *after.Tags["env"] != "b" ||
		*after.Properties.ReservationID != *res.Properties.ReservationID {
		t.Fatalf("update = %+v, %v", after.CapacityReservation, err)
	}

	_, err = groups.Delete(ctx, "rg-1", "crg-1", nil)
	wantARMError(t, err, http.StatusConflict, "OperationNotAllowed")

	del, err := reservations.BeginDelete(ctx, "rg-1", "crg-1", "cr-1", nil)
	if err == nil {
		_, err = del.PollUntilDone(ctx, pollFast())
	}

	if err != nil {
		t.Fatalf("delete reservation: %v", err)
	}

	_, err = reservations.Get(ctx, "rg-1", "crg-1", "cr-1", nil)
	wantARMError(t, err, http.StatusNotFound, "ResourceNotFound")

	if _, err := groups.Delete(ctx, "rg-1", "crg-1", nil); err != nil {
		t.Fatalf("delete empty group: %v", err)
	}
}

func TestSDKCapacityReservationErrors(t *testing.T) {
	ts, _ := newPlacementServer(t)
	ctx := context.Background()
	opts := sdkClientOptions(ts)

	groups, _ := armcompute.NewCapacityReservationGroupsClient(ppgSub, sdkconfig.AzureCredential(), opts)
	reservations, _ := armcompute.NewCapacityReservationsClient(ppgSub, sdkconfig.AzureCredential(), opts)

	_, err := putReservation(ctx, reservations, "missing", "cr-1", 1)
	wantARMError(t, err, http.StatusNotFound, "ParentResourceNotFound")

	for _, g := range []armcompute.CapacityReservationGroup{
		{Location: to.Ptr("eastus"), Zones: []*string{to.Ptr("1")}},
		{Location: to.Ptr("eastus")},
	} {
		name := "zonal"
		if len(g.Zones) == 0 {
			name = "regional"
		}

		if _, err := groups.CreateOrUpdate(ctx, "rg-1", name, g, nil); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		group string
		zones []string
	}{
		{"zonal", nil},                // a zonal group needs a zone
		{"zonal", []string{"3"}},      // not one of the group's zones
		{"zonal", []string{"1", "2"}}, // more than one zone
		{"regional", []string{"1"}},   // a regional group takes no zone
	}

	for _, c := range cases {
		_, err := putReservation(ctx, reservations, c.group, "cr-x", 1, c.zones...)
		wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")
	}

	_, err = putReservation(ctx, reservations, "regional", "cr-neg", -1)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")

	if _, err := putReservation(ctx, reservations, "zonal", "cr-1", 1, "1"); err != nil {
		t.Fatal(err)
	}

	_, err = groups.CreateOrUpdate(ctx, "rg-1", "zonal", armcompute.CapacityReservationGroup{
		Location: to.Ptr("eastus"), Zones: []*string{to.Ptr("2")},
	}, nil)
	wantARMError(t, err, http.StatusBadRequest, "InvalidParameter")
}
