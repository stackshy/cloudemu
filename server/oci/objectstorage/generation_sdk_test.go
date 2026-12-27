package objectstorage_test

import (
	"io"
	"strings"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestGenerationMovesOnWireWrite: a bucket, an object and a delete over the SDK
// move the generation, so the next save writes them; a get does not.
func TestGenerationMovesOnWireWrite(t *testing.T) {
	cloud := ociprovider.New()
	client, ns := sdkFor(t, cloud)
	bucket, object := common.String("b"), common.String("o")

	err := snapshottest.MovesOnWrites(cloud.ObjectStorage,
		snapshottest.Call{Name: "CreateBucket", Do: func() error {
			_, err := client.CreateBucket(t.Context(), objectstorage.CreateBucketRequest{
				NamespaceName:       ns,
				CreateBucketDetails: objectstorage.CreateBucketDetails{Name: bucket, CompartmentId: common.String(config.DefaultTenancyOCID)},
			})

			return err
		}},
		snapshottest.Call{Name: "PutObject", Do: func() error {
			_, err := client.PutObject(t.Context(), objectstorage.PutObjectRequest{
				NamespaceName: ns, BucketName: bucket, ObjectName: object,
				ContentLength: common.Int64(4), PutObjectBody: io.NopCloser(strings.NewReader("body")),
			})

			return err
		}},
		snapshottest.Call{Name: "GetObject", Do: func() error {
			out, err := client.GetObject(t.Context(), objectstorage.GetObjectRequest{NamespaceName: ns, BucketName: bucket, ObjectName: object})
			if err == nil {
				err = out.Content.Close()
			}

			return err
		}, Read: true},
		snapshottest.Call{Name: "DeleteObject", Do: func() error {
			_, err := client.DeleteObject(t.Context(), objectstorage.DeleteObjectRequest{NamespaceName: ns, BucketName: bucket, ObjectName: object})

			return err
		}},
	)
	require.NoError(t, err)
}
