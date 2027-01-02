package objectstorage_test

import (
	"io"
	"strings"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
)

// TestSDKListObjectsStart pages ListObjects as the API defines it: start is
// an object name, inclusive, and nextStartWith names the first object of the
// next page.
func TestSDKListObjectsStart(t *testing.T) {
	ctx := t.Context()
	c, ns := sdkFor(t, ociprovider.New())
	bucket := common.String("listed")

	_, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: bucket, CompartmentId: common.String(config.DefaultTenancyOCID),
		},
	})
	require.NoError(t, err)

	for _, k := range []string{"a", "b", "c", "dir/1", "dir/2", "z"} {
		_, err := c.PutObject(ctx, objectstorage.PutObjectRequest{
			NamespaceName: ns, BucketName: bucket, ObjectName: common.String(k),
			ContentLength: common.Int64(1), PutObjectBody: io.NopCloser(strings.NewReader("x")),
		})
		require.NoError(t, err)
	}

	list := func(start, startAfter, delimiter *string) (names, prefixes []string, next string) {
		out, err := c.ListObjects(ctx, objectstorage.ListObjectsRequest{
			NamespaceName: ns, BucketName: bucket, Start: start, StartAfter: startAfter,
			Delimiter: delimiter, Limit: common.Int(2),
		})
		require.NoError(t, err)
		assert.Empty(t, out.RawResponse.Header.Get("opc-next-page"), "ListObjects pages by nextStartWith only")

		for i := range out.Objects {
			names = append(names, *out.Objects[i].Name)
		}

		if out.NextStartWith != nil {
			next = *out.NextStartWith
		}

		return names, out.Prefixes, next
	}

	names, _, next := list(common.String("b"), nil, nil)
	assert.Equal(t, []string{"b", "c"}, names)
	assert.Equal(t, "dir/1", next)

	names, prefixes, next := list(&next, nil, common.String("/"))
	assert.Equal(t, []string{"z"}, names)
	assert.Equal(t, []string{"dir/"}, prefixes)
	assert.Empty(t, next)

	names, _, next = list(common.String("bb"), nil, nil)
	assert.Equal(t, []string{"c", "dir/1"}, names, "no object has to be named start")
	assert.Equal(t, "dir/2", next)

	names, _, next = list(nil, common.String("b"), nil)
	assert.Equal(t, []string{"c", "dir/1"}, names, "startAfter excludes the named object")
	assert.Equal(t, "dir/2", next)

	names, _, next = list(&next, nil, nil)
	assert.Equal(t, []string{"dir/2", "z"}, names, "resume with inclusive start")
	assert.Empty(t, next)

	names, _, next = list(nil, common.String("bb"), nil)
	assert.Equal(t, []string{"c", "dir/1"}, names, "startAfter can fall between names")
	assert.Equal(t, "dir/2", next)
}

// TestSDKListObjectVersionsPages pages ListObjectVersions as the API defines
// it: start is an object name, inclusive, and opc-next-page carries on right
// after the last version, also when that version is deleted in between.
func TestSDKListObjectVersionsPages(t *testing.T) {
	ctx := t.Context()
	c, ns := sdkFor(t, ociprovider.New())
	bucket := common.String("versions")

	_, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: bucket, CompartmentId: common.String(config.DefaultTenancyOCID),
			Versioning: objectstorage.CreateBucketDetailsVersioningEnabled,
		},
	})
	require.NoError(t, err)

	for _, k := range []string{"a", "k", "k", "k", "z"} {
		_, err := c.PutObject(ctx, objectstorage.PutObjectRequest{
			NamespaceName: ns, BucketName: bucket, ObjectName: common.String(k),
			ContentLength: common.Int64(1), PutObjectBody: io.NopCloser(strings.NewReader("x")),
		})
		require.NoError(t, err)
	}

	list := func(page *string) (items []objectstorage.ObjectVersionSummary, next *string) {
		out, err := c.ListObjectVersions(ctx, objectstorage.ListObjectVersionsRequest{
			NamespaceName: ns, BucketName: bucket, Start: common.String("b"), Limit: common.Int(2), Page: page,
		})
		require.NoError(t, err)

		return out.Items, out.OpcNextPage
	}

	first, next := list(nil)
	require.Len(t, first, 2)
	assert.Equal(t, "k", *first[0].Name, "the page starts at the first name not before start")
	assert.Equal(t, "k", *first[1].Name)
	require.NotNil(t, next)

	_, err = c.DeleteObject(ctx, objectstorage.DeleteObjectRequest{
		NamespaceName: ns, BucketName: bucket, ObjectName: common.String("k"), VersionId: first[1].VersionId,
	})
	require.NoError(t, err)

	second, next := list(next)
	require.Len(t, second, 2)
	assert.Equal(t, "k", *second[0].Name, "the oldest version is not skipped")
	assert.Equal(t, "z", *second[1].Name)
	assert.Nil(t, next)

	_, err = c.ListObjectVersions(ctx, objectstorage.ListObjectVersionsRequest{
		NamespaceName: ns, BucketName: bucket, Page: common.String("bogus"),
	})

	var svcErr common.ServiceError
	require.ErrorAs(t, err, &svcErr)
	assert.Equal(t, 400, svcErr.GetHTTPStatusCode())
	assert.Equal(t, "InvalidParameter", svcErr.GetCode())
}
