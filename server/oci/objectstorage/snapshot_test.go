package objectstorage_test

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// sdkFor returns a client of cloud and its namespace.
func sdkFor(t *testing.T, cloud *ociprovider.Provider) (c objectstorage.ObjectStorageClient, namespace *string) {
	t.Helper()

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	cfg, err := sdkconfig.OCI()
	require.NoError(t, err)

	c, err = objectstorage.NewObjectStorageClientWithConfigurationProvider(cfg)
	require.NoError(t, err)

	c.Host = ts.URL

	ns, err := c.GetNamespace(t.Context(), objectstorage.GetNamespaceRequest{})
	require.NoError(t, err)

	return c, ns.Value
}

// TestSDKObjectBodiesSurviveProviderRestore exports a provider and restores
// it into a fresh one. With bodies the object reads back with the same bytes,
// ETag and Content-MD5; without them it is an empty object.
func TestSDKObjectBodiesSurviveProviderRestore(t *testing.T) {
	ctx := t.Context()
	src := ociprovider.New()
	c, ns := sdkFor(t, src)
	bucket, data := common.String("kept"), bytes.Repeat([]byte("object"), 5000)

	_, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: bucket, CompartmentId: common.String(config.DefaultTenancyOCID),
		},
	})
	require.NoError(t, err)

	put := func(name string, body []byte) objectstorage.PutObjectResponse {
		out, err := c.PutObject(ctx, objectstorage.PutObjectRequest{
			NamespaceName: ns, BucketName: bucket, ObjectName: common.String(name),
			PutObjectBody: io.NopCloser(bytes.NewReader(body)), ContentLength: common.Int64(int64(len(body))),
		})
		require.NoError(t, err)

		return out
	}
	object, empty := put("k", data), put("empty", nil)

	for name, tc := range map[string]struct {
		opts persist.Options
		want []byte
		md5  *string
	}{
		"with bodies":   {persist.Options{IncludeBodies: true}, data, object.OpcContentMd5},
		"metadata only": {persist.Options{}, []byte{}, empty.OpcContentMd5},
	} {
		t.Run(name, func(t *testing.T) {
			rc, rns := sdkFor(t, restoredOCI(t, src, tc.opts))
			require.Equal(t, ns, rns)

			got, err := rc.GetObject(ctx, objectstorage.GetObjectRequest{NamespaceName: ns, BucketName: bucket, ObjectName: common.String("k")})
			require.NoError(t, err)
			defer got.Content.Close()

			b, err := io.ReadAll(got.Content)
			require.NoError(t, err)
			assert.True(t, bytes.Equal(tc.want, b), "%d bytes, want %d", len(b), len(tc.want))
			assert.Equal(t, int64(len(tc.want)), *got.ContentLength)
			assert.Equal(t, tc.md5, got.ContentMd5)

			if name == "with bodies" {
				assert.Equal(t, object.ETag, got.ETag)
			}
		})
	}
}

// restoredOCI exports src and restores it into a new provider.
func restoredOCI(t *testing.T, src *ociprovider.Provider, opts persist.Options) *ociprovider.Provider {
	t.Helper()

	from, err := src.SnapshotServices()
	require.NoError(t, err)

	snap, err := persisttest.Save(context.Background(), from, opts)
	require.NoError(t, err)

	dst := ociprovider.New()

	to, err := dst.SnapshotServices()
	require.NoError(t, err)
	require.NoError(t, persisttest.Load(context.Background(), to, snap))

	return dst
}
