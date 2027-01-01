package objectstorage_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestSDKDeleteBucketWithPAR: a bucket is deleted only after its
// pre-authenticated requests.
func TestSDKDeleteBucketWithPAR(t *testing.T) {
	client, ns := sdkFor(t, ociprovider.New())
	ctx, bucket := t.Context(), common.String("shared")

	_, err := client.CreateBucket(ctx, objectstorage.CreateBucketRequest{NamespaceName: ns,
		CreateBucketDetails: objectstorage.CreateBucketDetails{Name: bucket, CompartmentId: common.String(config.DefaultTenancyOCID)}})
	require.NoError(t, err)

	par, err := client.CreatePreauthenticatedRequest(ctx, objectstorage.CreatePreauthenticatedRequestRequest{
		NamespaceName: ns, BucketName: bucket,
		CreatePreauthenticatedRequestDetails: objectstorage.CreatePreauthenticatedRequestDetails{
			Name:        common.String("read"),
			AccessType:  objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeAnyobjectread,
			TimeExpires: &common.SDKTime{Time: time.Now().Add(time.Hour)},
		},
	})
	require.NoError(t, err)

	_, err = client.DeleteBucket(ctx, objectstorage.DeleteBucketRequest{NamespaceName: ns, BucketName: bucket})

	var se common.ServiceError

	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusConflict, se.GetHTTPStatusCode())
	assert.Equal(t, "BucketNotEmpty", se.GetCode())

	_, err = client.DeletePreauthenticatedRequest(ctx, objectstorage.DeletePreauthenticatedRequestRequest{
		NamespaceName: ns, BucketName: bucket, ParId: par.Id})
	require.NoError(t, err)

	_, err = client.DeleteBucket(ctx, objectstorage.DeleteBucketRequest{NamespaceName: ns, BucketName: bucket})
	require.NoError(t, err)
}
