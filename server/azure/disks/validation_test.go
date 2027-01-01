package disks_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

func diskBody(sku string, size int32, opt armcompute.DiskCreateOption) armcompute.Disk {
	p := &armcompute.DiskProperties{CreationData: &armcompute.CreationData{CreateOption: to.Ptr(opt)}}
	if size != 0 {
		p.DiskSizeGB = to.Ptr(size)
	}

	d := armcompute.Disk{Location: to.Ptr("eastus"), Properties: p}
	if sku != "" {
		d.SKU = &armcompute.DiskSKU{Name: to.Ptr(armcompute.DiskStorageAccountTypes(sku))}
	}

	return d
}

func TestSDKDiskValidation(t *testing.T) {
	cloudP := cloudemu.NewAzure()
	ts := httptest.NewTLSServer(azureserver.New(azureserver.Drivers{
		VirtualMachines: cloudP.VirtualMachines, Disks: cloudP.VirtualMachines,
	}))
	t.Cleanup(ts.Close)
	ensureRG(t, ts, "sub-1", "rg-1")

	client := newDisksClient(t, ts)
	ctx := context.Background()

	create := func(name string, d armcompute.Disk) error {
		p, err := client.BeginCreateOrUpdate(ctx, "rg-1", name, d, nil)
		if err != nil {
			return err
		}

		_, err = p.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})

		return err
	}

	code := func(err error) string {
		var re *azcore.ResponseError
		if errors.As(err, &re) {
			return re.ErrorCode
		}

		return ""
	}

	if err := create("ok", diskBody("Premium_LRS", 16, armcompute.DiskCreateOptionEmpty)); err != nil {
		t.Fatalf("create: %v", err)
	}

	for _, sku := range []string{"Standard_LRS", "StandardSSD_LRS", "UltraSSD_LRS", "Premium_ZRS", "StandardSSD_ZRS", "PremiumV2_LRS"} {
		if err := create("sku-"+sku, diskBody(sku, 8, armcompute.DiskCreateOptionEmpty)); err != nil {
			t.Errorf("valid sku %s rejected: %v", sku, err)
		}
	}

	if err := create("bogus", diskBody("Bogus", 8, armcompute.DiskCreateOptionEmpty)); code(err) != "InvalidParameter" {
		t.Errorf("bogus sku: want InvalidParameter, got %v", err)
	}

	if err := create("nosize", diskBody("Premium_LRS", 0, armcompute.DiskCreateOptionEmpty)); code(err) != "InvalidParameter" {
		t.Errorf("empty disk without size: want InvalidParameter, got %v", err)
	}

	noLocation := diskBody("Premium_LRS", 8, armcompute.DiskCreateOptionEmpty)
	noLocation.Location = nil

	if err := create("nolocation", noLocation); code(err) != "LocationRequired" {
		t.Errorf("disk without location: want LocationRequired, got %v", err)
	}

	if err := create("bogusoption", diskBody("Premium_LRS", 8, "Bogus")); code(err) != "InvalidParameter" {
		t.Errorf("bogus createOption: want InvalidParameter, got %v", err)
	}

	for _, name := range []string{"nolocation", "bogusoption"} {
		if _, err := client.Get(ctx, "rg-1", name, nil); code(err) != "ResourceNotFound" {
			t.Errorf("refused disk %s: want ResourceNotFound, got %v", name, err)
		}
	}

	if err := create("ok", diskBody("Premium_LRS", 8, armcompute.DiskCreateOptionEmpty)); code(err) != "InvalidParameter" {
		t.Errorf("shrink 16->8: want InvalidParameter, got %v", err)
	}

	if err := create("ok", diskBody("Premium_LRS", 32, armcompute.DiskCreateOptionEmpty)); err != nil {
		t.Errorf("grow 16->32: %v", err)
	}

	if err := create("lower", diskBody("standard_lrs", 8, armcompute.DiskCreateOptionEmpty)); err != nil {
		t.Fatalf("lower-case sku: %v", err)
	}

	if g, err := client.Get(ctx, "rg-1", "lower", nil); err != nil || *g.SKU.Name != armcompute.DiskStorageAccountTypesStandardLRS {
		t.Errorf("sku not normalized: %v %v", g.SKU, err)
	}

	if err := create("loweroption", diskBody("Premium_LRS", 8, "empty")); err != nil {
		t.Fatalf("lower-case createOption: %v", err)
	}

	if g, err := client.Get(ctx, "rg-1", "loweroption", nil); err != nil ||
		*g.Properties.CreationData.CreateOption != armcompute.DiskCreateOptionEmpty {
		t.Errorf("createOption not normalized: %+v %v", g.Properties, err)
	}

	got, err := client.Get(ctx, "rg-1", "ok", nil)
	if err != nil || *got.Properties.DiskSizeGB != 32 {
		t.Errorf("after grow: size=%v err=%v", got.Properties.DiskSizeGB, err)
	}
}
