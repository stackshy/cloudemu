package oci_test

import (
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/oracle/oci-go-sdk/v65/workrequests"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// TestWorkRequestAfterRestore drives the real workrequests client: the work
// request of a compartment delete is still there on a server over the restored
// provider, the way a --persist restart serves it.
func TestWorkRequestAfterRestore(t *testing.T) {
	ctx := t.Context()
	p := ociprovider.New()

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(p)))
	defer ts.Close()

	iam := newSDKIdentity(t, ts.URL)
	home := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "gone")

	deleted, err := iam.DeleteCompartment(ctx, identity.DeleteCompartmentRequest{CompartmentId: home.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)
	require.NotNil(t, deleted.OpcWorkRequestId)

	services, err := p.SnapshotServices()
	require.NoError(t, err)

	saved, err := persisttest.Save(ctx, services, persist.Options{})
	require.NoError(t, err)

	fresh := ociprovider.New()

	freshServices, err := fresh.SnapshotServices()
	require.NoError(t, err)
	require.NoError(t, persisttest.Load(ctx, freshServices, saved))

	restored := httptest.NewServer(ociserver.New(ociserver.DriversFrom(fresh)))
	defer restored.Close()

	client, err := workrequests.NewWorkRequestClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	client.Host = restored.URL

	got, err := client.GetWorkRequest(ctx, workrequests.GetWorkRequestRequest{
		WorkRequestId: deleted.OpcWorkRequestId, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, "DELETE_COMPARTMENT", *got.OperationType)
	assert.Equal(t, workrequests.WorkRequestStatusSucceeded, got.Status)
	assert.Equal(t, config.DefaultTenancyOCID, *got.CompartmentId)
	require.Len(t, got.Resources, 1)
	assert.Equal(t, *home.Id, *got.Resources[0].Identifier)
	assert.Equal(t, workrequests.WorkRequestResourceActionTypeDeleted, got.Resources[0].ActionType)

	list, err := client.ListWorkRequests(ctx, workrequests.ListWorkRequestsRequest{
		CompartmentId: common.String(config.DefaultTenancyOCID), RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Len(t, list.Items, 2, "the create and the delete")
}
