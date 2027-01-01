package oci_test

import (
	"net/http"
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

// TestWorkRequestListFiltersAndPages drives ListWorkRequests of the real
// workrequests client: resourceId narrows the list, limit and page walk it
// oldest first, and a page the server never issued is refused.
func TestWorkRequestListFiltersAndPages(t *testing.T) {
	ctx := t.Context()

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(ociprovider.New())))
	defer ts.Close()

	iam := newSDKIdentity(t, ts.URL)
	gone := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "gone")
	kept := createSDKCompartment(t, iam, config.DefaultTenancyOCID, "kept")

	_, err := iam.DeleteCompartment(ctx, identity.DeleteCompartmentRequest{CompartmentId: gone.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	client, err := workrequests.NewWorkRequestClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	client.Host = ts.URL

	// call is the operation and the resource of one work request.
	type call struct{ operation, resource string }

	// walk lists one work request per page until opc-next-page is empty.
	walk := func(t *testing.T, resourceID *string) []call {
		t.Helper()

		const maxPages = 10

		var (
			got  []call
			page *string
		)

		for range maxPages {
			list, err := client.ListWorkRequests(ctx, workrequests.ListWorkRequestsRequest{
				CompartmentId: common.String(config.DefaultTenancyOCID), ResourceId: resourceID,
				Limit: common.Int(1), Page: page, RequestMetadata: sdkMeta,
			})
			require.NoError(t, err)
			require.Len(t, list.Items, 1, "limit=1 answers one work request a page")

			one, err := client.GetWorkRequest(ctx, workrequests.GetWorkRequestRequest{
				WorkRequestId: list.Items[0].Id, RequestMetadata: sdkMeta,
			})
			require.NoError(t, err)
			require.Len(t, one.Resources, 1)

			got = append(got, call{*one.OperationType, *one.Resources[0].Identifier})

			if page = list.OpcNextPage; page == nil || *page == "" {
				return got
			}
		}

		require.Fail(t, "opc-next-page never became empty")

		return nil
	}

	created := call{"CREATE_COMPARTMENT", *gone.Id}
	other := call{"CREATE_COMPARTMENT", *kept.Id}
	deleted := call{"DELETE_COMPARTMENT", *gone.Id}

	t.Run("resourceId matches", func(t *testing.T) {
		list, err := client.ListWorkRequests(ctx, workrequests.ListWorkRequestsRequest{
			CompartmentId: common.String(config.DefaultTenancyOCID), ResourceId: gone.Id, RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)
		require.Len(t, list.Items, 2, "the other compartment's create is left out")
		assert.Equal(t, created.operation, *list.Items[0].OperationType)
		assert.Equal(t, deleted.operation, *list.Items[1].OperationType)
	})

	t.Run("resourceId matches nothing", func(t *testing.T) {
		list, err := client.ListWorkRequests(ctx, workrequests.ListWorkRequestsRequest{
			CompartmentId: common.String(config.DefaultTenancyOCID), ResourceId: common.String(missingOCID),
			RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)
		assert.Empty(t, list.Items)
	})

	t.Run("limit pages the list", func(t *testing.T) {
		assert.Equal(t, []call{created, other, deleted}, walk(t, nil))
		assert.Equal(t, []call{created, deleted}, walk(t, gone.Id))
	})

	t.Run("invalid page", func(t *testing.T) {
		_, err := client.ListWorkRequests(ctx, workrequests.ListWorkRequestsRequest{
			CompartmentId: common.String(config.DefaultTenancyOCID), Page: common.String("bogus"), RequestMetadata: sdkMeta,
		})
		require.Error(t, err)

		refused, ok := common.IsServiceError(err)
		require.True(t, ok, "%v", err)
		assert.Equal(t, http.StatusBadRequest, refused.GetHTTPStatusCode())
		assert.Equal(t, "InvalidParameter", refused.GetCode())
	})
}
