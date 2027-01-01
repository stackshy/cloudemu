package oci_test

import (
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/nosql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
)

// TestNoSQLSDKListWorkRequests: the NoSQL client reads work requests and their
// errors and logs from a collection, not from a bare array.
func TestNoSQLSDKListWorkRequests(t *testing.T) {
	ctx := t.Context()

	client, err := nosql.NewNosqlClientWithConfigurationProvider(sdkConfig(t))
	require.NoError(t, err)

	client.Host = newSDKHost(t)
	compartment := common.String(config.DefaultTenancyOCID)

	created, err := client.CreateTable(ctx, nosql.CreateTableRequest{
		CreateTableDetails: nosql.CreateTableDetails{
			CompartmentId: compartment,
			Name:          common.String("orders"),
			DdlStatement:  common.String("CREATE TABLE orders (id INTEGER, PRIMARY KEY(id))"),
			TableLimits: &nosql.TableLimits{
				MaxReadUnits: common.Int(1), MaxWriteUnits: common.Int(1), MaxStorageInGBs: common.Int(1),
			},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	list, err := client.ListWorkRequests(ctx, nosql.ListWorkRequestsRequest{
		CompartmentId: compartment, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	assert.Equal(t, *created.OpcWorkRequestId, *list.Items[0].Id)
	assert.Equal(t, nosql.WorkRequestSummaryStatusSucceeded, list.Items[0].Status)

	errs, err := client.ListWorkRequestErrors(ctx, nosql.ListWorkRequestErrorsRequest{
		WorkRequestId: created.OpcWorkRequestId, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Empty(t, errs.Items)

	logs, err := client.ListWorkRequestLogs(ctx, nosql.ListWorkRequestLogsRequest{
		WorkRequestId: created.OpcWorkRequestId, RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)
	assert.Empty(t, logs.Items)
}
