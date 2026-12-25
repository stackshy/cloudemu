//go:build unix

package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armlocks"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeLocks holds the Azure management lock rows.
func TestServeLocks(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "azure/locks", Run: azureLocks},
	})
}

// azureLocks is G40: a CanNotDelete lock on a resource group refuses the
// delete of a VNet in it with 409 ScopeLocked; a ReadOnly lock refuses a PUT
// of it the same way. Removing the lock allows both again.
func azureLocks(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	const rg, vnet = "rg-g40", "g40-vnet"

	if err := c.group(ctx, rg); err != nil {
		return err
	}

	if err := c.vnet(ctx, rg, vnet); err != nil {
		return fmt.Errorf("create vnet: %w", err)
	}

	locks, err := armlocks.NewManagementLocksClient(azureSub, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	lock := func(name string, level armlocks.LockLevel) error {
		_, err := locks.CreateOrUpdateAtResourceGroupLevel(ctx, rg, name,
			armlocks.ManagementLockObject{Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(level)}}, nil)
		if err != nil {
			return fmt.Errorf("create %s lock: %w", level, err)
		}

		return nil
	}

	if err := lock("no-delete", armlocks.LockLevelCanNotDelete); err != nil {
		return err
	}

	_, err = c.vnets.BeginDelete(ctx, rg, vnet, nil)
	if err := wantAPIError("delete under CanNotDelete", err, http.StatusConflict, "ScopeLocked"); err != nil {
		return err
	}

	if _, err := locks.DeleteAtResourceGroupLevel(ctx, rg, "no-delete", nil); err != nil {
		return fmt.Errorf("delete CanNotDelete lock: %w", err)
	}

	if err := lock("read-only", armlocks.LockLevelReadOnly); err != nil {
		return err
	}

	_, err = c.vnets.BeginCreateOrUpdate(ctx, rg, vnet, armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"changed": to.Ptr("yes")},
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.40.0.0/16")}},
		},
	}, nil)
	if err := wantAPIError("PUT under ReadOnly", err, http.StatusConflict, "ScopeLocked"); err != nil {
		return err
	}

	if _, err := locks.DeleteAtResourceGroupLevel(ctx, rg, "read-only", nil); err != nil {
		return fmt.Errorf("delete ReadOnly lock: %w", err)
	}

	poller, err := c.vnets.BeginDelete(ctx, rg, vnet, nil)
	if err != nil {
		return fmt.Errorf("delete after the locks are gone: %w", err)
	}

	_, err = poller.PollUntilDone(ctx, nil)

	return err
}
