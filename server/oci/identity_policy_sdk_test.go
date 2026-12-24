package oci_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// TestIdentityPolicySDKVersionDate drives policy CRUD through oci-go-sdk.
// The SDK types versionDate as a calendar date and rejects any response that
// carries a full timestamp, which used to break every policy call (and the
// Terraform OCI provider built on it).
func TestIdentityPolicySDKVersionDate(t *testing.T) {
	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(ociprovider.New())))
	t.Cleanup(ts.Close)

	iam, err := identity.NewIdentityClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)
	iam.Host = ts.URL

	ctx := context.Background()
	meta := common.RequestMetadata{RetryPolicy: &noRetry}
	tenancy := common.String(config.DefaultTenancyOCID)

	plain, err := iam.CreatePolicy(ctx, identity.CreatePolicyRequest{
		CreatePolicyDetails: identity.CreatePolicyDetails{
			CompartmentId: tenancy,
			Name:          common.String("plain"),
			Description:   common.String("no version date"),
			Statements:    []string{"Allow group Admins to manage all-resources in tenancy"},
		},
		RequestMetadata: meta,
	})
	require.NoError(t, err, "the SDK must be able to parse the CreatePolicy response")
	assert.Nil(t, plain.VersionDate, "OCI reports no versionDate unless one was set")

	pinned := common.SDKDate{Date: time.Date(2016, 8, 25, 0, 0, 0, 0, time.UTC)}

	dated, err := iam.CreatePolicy(ctx, identity.CreatePolicyRequest{
		CreatePolicyDetails: identity.CreatePolicyDetails{
			CompartmentId: tenancy,
			Name:          common.String("dated"),
			Description:   common.String("pinned to a date"),
			Statements:    []string{"Allow group Admins to read buckets in tenancy"},
			VersionDate:   &pinned,
		},
		RequestMetadata: meta,
	})
	require.NoError(t, err)
	require.NotNil(t, dated.VersionDate)
	assert.Equal(t, "2016-08-25", dated.VersionDate.String())

	got, err := iam.GetPolicy(ctx, identity.GetPolicyRequest{PolicyId: dated.Id, RequestMetadata: meta})
	require.NoError(t, err)
	require.NotNil(t, got.VersionDate)
	assert.Equal(t, "2016-08-25", got.VersionDate.String())

	listed, err := iam.ListPolicies(ctx, identity.ListPoliciesRequest{CompartmentId: tenancy, RequestMetadata: meta})
	require.NoError(t, err)
	require.Len(t, listed.Items, 2)

	for _, item := range listed.Items {
		if *item.Id == *dated.Id {
			require.NotNil(t, item.VersionDate)
			assert.Equal(t, "2016-08-25", item.VersionDate.String())
		} else {
			assert.Nil(t, item.VersionDate)
		}
	}

	moved := common.SDKDate{Date: time.Date(2020, 1, 31, 0, 0, 0, 0, time.UTC)}

	updated, err := iam.UpdatePolicy(ctx, identity.UpdatePolicyRequest{
		PolicyId:            dated.Id,
		UpdatePolicyDetails: identity.UpdatePolicyDetails{VersionDate: &moved},
		RequestMetadata:     meta,
	})
	require.NoError(t, err)
	require.NotNil(t, updated.VersionDate)
	assert.Equal(t, "2020-01-31", updated.VersionDate.String())

	updated, err = iam.UpdatePolicy(ctx, identity.UpdatePolicyRequest{
		PolicyId: dated.Id,
		UpdatePolicyDetails: identity.UpdatePolicyDetails{
			Statements: []string{"Allow group Admins to manage buckets in tenancy"},
		},
		RequestMetadata: meta,
	})
	require.NoError(t, err)
	require.NotNil(t, updated.VersionDate)
	assert.Equal(t, "2020-01-31", updated.VersionDate.String(), "a statement change keeps the date")

	_, err = iam.DeletePolicy(ctx, identity.DeletePolicyRequest{PolicyId: plain.Id, RequestMetadata: meta})
	require.NoError(t, err)
}
