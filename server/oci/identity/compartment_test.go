package identity_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/oracle/oci-go-sdk/v65/workrequests"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// TestDeleteWorkRequestFails: OCI accepts the delete of a compartment that holds
// a VCN and fails its work request. The compartment is ACTIVE again and the VCN
// stays reachable.
func TestDeleteWorkRequestFails(t *testing.T) {
	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(ociprovider.New())))
	defer ts.Close()

	cfg, err := sdkconfig.OCI()
	require.NoError(t, err)

	iam, err := identity.NewIdentityClientWithConfigurationProvider(cfg)
	require.NoError(t, err)

	net, err := core.NewVirtualNetworkClientWithConfigurationProvider(cfg)
	require.NoError(t, err)

	work, err := workrequests.NewWorkRequestClientWithConfigurationProvider(cfg)
	require.NoError(t, err)

	iam.Host, net.Host, work.Host = ts.URL, ts.URL, ts.URL
	ctx, once := t.Context(), common.NoRetryPolicy()
	meta := common.RequestMetadata{RetryPolicy: &once}

	made, err := iam.CreateCompartment(ctx, identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String("net"), Description: common.String("holds a VCN"),
		},
		RequestMetadata: meta,
	})
	require.NoError(t, err)

	vcn, err := net.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{CompartmentId: made.Id, CidrBlocks: []string{"10.0.0.0/16"}}, RequestMetadata: meta,
	})
	require.NoError(t, err)

	// remove deletes the compartment and returns the work request and the state
	// the compartment is in after it.
	remove := func() (workrequests.WorkRequest, identity.CompartmentLifecycleStateEnum) {
		gone, err := iam.DeleteCompartment(ctx, identity.DeleteCompartmentRequest{CompartmentId: made.Id, RequestMetadata: meta})
		require.NoError(t, err)
		assert.Equal(t, http.StatusAccepted, gone.RawResponse.StatusCode)
		require.NotNil(t, gone.OpcWorkRequestId)

		wr, err := work.GetWorkRequest(ctx, workrequests.GetWorkRequestRequest{WorkRequestId: gone.OpcWorkRequestId, RequestMetadata: meta})
		require.NoError(t, err)

		now, err := iam.GetCompartment(ctx, identity.GetCompartmentRequest{CompartmentId: made.Id, RequestMetadata: meta})
		require.NoError(t, err)

		return wr.WorkRequest, now.LifecycleState
	}

	failed, state := remove()
	assert.Equal(t, workrequests.WorkRequestStatusFailed, failed.Status)
	assert.Equal(t, identity.CompartmentLifecycleStateActive, state)

	errs, err := work.ListWorkRequestErrors(ctx, workrequests.ListWorkRequestErrorsRequest{WorkRequestId: failed.Id, RequestMetadata: meta})
	require.NoError(t, err)
	require.Len(t, errs.Items, 1)
	assert.Contains(t, *errs.Items[0].Message, "still holds ocid1.")

	_, err = net.GetVcn(ctx, core.GetVcnRequest{VcnId: vcn.Id, RequestMetadata: meta})
	require.NoError(t, err)

	_, err = net.DeleteVcn(ctx, core.DeleteVcnRequest{VcnId: vcn.Id, RequestMetadata: meta})
	require.NoError(t, err)

	done, state := remove()
	assert.Equal(t, workrequests.WorkRequestStatusSucceeded, done.Status)
	assert.Equal(t, identity.CompartmentLifecycleStateDeleted, state)
}
