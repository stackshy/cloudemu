package synapse_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const settingsPool = "dwpool"

// TestSQLPoolSettings drives transparent data encryption and the geo backup
// policy of a SQL pool with the real armsynapse clients: the defaults of a new
// pool, a write, the read back and the list.
func TestSQLPoolSettings(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	f, err := armsynapse.NewClientFactory(subID, sdkconfig.AzureCredential(), clientOpts(ts))
	if err != nil {
		t.Fatal(err)
	}

	createWorkspace(t, ctx, f.NewWorkspacesClient())

	p, err := f.NewSQLPoolsClient().BeginCreate(ctx, rgName, wsName, settingsPool, armsynapse.SQLPool{
		Location: to.Ptr("eastus"), SKU: &armsynapse.SKU{Name: to.Ptr("DW100c")},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.PollUntilDone(ctx, nil); err != nil {
		t.Fatal(err)
	}

	if err := poolEncryption(ctx, f); err != nil {
		t.Errorf("transparent data encryption: %v", err)
	}

	if err := poolGeoBackup(ctx, f); err != nil {
		t.Errorf("geo backup policy: %v", err)
	}

	pool := "/subscriptions/" + subID + "/resourceGroups/" + rgName + "/providers/Microsoft.Synapse/workspaces/" + wsName +
		"/sqlPools/" + settingsPool
	if err := errors.Join(
		wantStatus(ctx, ts, http.MethodGet, pool+"/transparentDataEncryption/other", http.StatusNotFound),
		wantStatus(ctx, ts, http.MethodGet, pool+"/geoBackupPolicies/other", http.StatusNotFound),
		wantStatus(ctx, ts, http.MethodGet, pool+"/geoBackupPolicies/Default/deeper", http.StatusNotFound),
		wantStatus(ctx, ts, http.MethodDelete, pool+"/geoBackupPolicies/Default", http.StatusMethodNotAllowed),
		wantStatus(ctx, ts, http.MethodPost, pool+"/geoBackupPolicies", http.StatusMethodNotAllowed),
	); err != nil {
		t.Error(err)
	}
}

func poolEncryption(ctx context.Context, f *armsynapse.ClientFactory) error {
	const current = armsynapse.TransparentDataEncryptionNameCurrent

	c := f.NewSQLPoolTransparentDataEncryptionsClient()
	body := func(s armsynapse.TransparentDataEncryptionStatus) armsynapse.TransparentDataEncryption {
		return armsynapse.TransparentDataEncryption{Properties: &armsynapse.TransparentDataEncryptionProperties{Status: to.Ptr(s)}}
	}

	got, err := c.Get(ctx, rgName, wsName, settingsPool, current, nil)
	if err != nil {
		return err
	}

	if *got.Name != "current" || *got.Properties.Status != armsynapse.TransparentDataEncryptionStatusDisabled {
		return fmt.Errorf("new pool: %s %s, want current Disabled", *got.Name, *got.Properties.Status)
	}

	put, err := c.CreateOrUpdate(ctx, rgName, wsName, settingsPool, current, body(armsynapse.TransparentDataEncryptionStatusEnabled), nil)
	if err != nil {
		return err
	}

	if *put.Properties.Status != armsynapse.TransparentDataEncryptionStatusEnabled {
		return fmt.Errorf("PUT answered %s", *put.Properties.Status)
	}

	page, err := c.NewListPager(rgName, wsName, settingsPool, nil).NextPage(ctx)
	if err != nil {
		return err
	}

	if len(page.Value) != 1 || *page.Value[0].Properties.Status != armsynapse.TransparentDataEncryptionStatusEnabled {
		return fmt.Errorf("list after PUT: %+v", page.Value)
	}

	_, badStatus := c.CreateOrUpdate(ctx, rgName, wsName, settingsPool, current, body("Paused"), nil)
	_, noPool := c.Get(ctx, rgName, wsName, "none", current, nil)

	return errors.Join(
		wantARMError("PUT of an unknown status", badStatus, http.StatusBadRequest, "InvalidParameter"),
		wantARMError("GET under a missing pool", noPool, http.StatusNotFound, "ParentResourceNotFound"),
	)
}

func poolGeoBackup(ctx context.Context, f *armsynapse.ClientFactory) error {
	const name = armsynapse.GeoBackupPolicyNameDefault

	c := f.NewSQLPoolGeoBackupPoliciesClient()
	body := func(s armsynapse.GeoBackupPolicyState) armsynapse.GeoBackupPolicy {
		return armsynapse.GeoBackupPolicy{Properties: &armsynapse.GeoBackupPolicyProperties{State: to.Ptr(s)}}
	}

	got, err := c.Get(ctx, rgName, wsName, settingsPool, name, nil)
	if err != nil {
		return err
	}

	if *got.Name != "Default" || *got.Properties.State != armsynapse.GeoBackupPolicyStateEnabled {
		return fmt.Errorf("new pool: %s %s, want Default Enabled", *got.Name, *got.Properties.State)
	}

	put, err := c.CreateOrUpdate(ctx, rgName, wsName, settingsPool, name, body(armsynapse.GeoBackupPolicyStateDisabled), nil)
	if err != nil {
		return err
	}

	if *put.Properties.State != armsynapse.GeoBackupPolicyStateDisabled {
		return fmt.Errorf("PUT answered %s", *put.Properties.State)
	}

	page, err := c.NewListPager(rgName, wsName, settingsPool, nil).NextPage(ctx)
	if err != nil {
		return err
	}

	if len(page.Value) != 1 || *page.Value[0].Properties.State != armsynapse.GeoBackupPolicyStateDisabled {
		return fmt.Errorf("list after PUT: %+v", page.Value)
	}

	_, badState := c.CreateOrUpdate(ctx, rgName, wsName, settingsPool, name, body("Paused"), nil)
	_, noPool := c.CreateOrUpdate(ctx, rgName, wsName, "none", name, body(armsynapse.GeoBackupPolicyStateEnabled), nil)

	return errors.Join(
		wantARMError("PUT of an unknown state", badState, http.StatusBadRequest, "InvalidParameter"),
		wantARMError("PUT under a missing pool", noPool, http.StatusNotFound, "ParentResourceNotFound"),
	)
}
