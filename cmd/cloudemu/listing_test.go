//go:build unix

package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"google.golang.org/api/iterator"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	listingBucket = "listing-bucket"
	listingPage   = 2
)

// listingKeys are the objects of every listing row, in name order.
var listingKeys = []string{"a", "b", "c", "d/1", "d/2", "e"} //nolint:gochecknoglobals // read-only fixture

// TestServeListing pages an object listing with each cloud's real SDK, by the
// position its API defines.
func TestServeListing(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "aws/s3-v1-marker", Run: listS3Marker},
		{Name: "aws/s3-v2-continuation-token", Run: listS3Token},
		{Name: "azure/blob-marker", Run: listBlobMarker},
		{Name: "gcp/gcs-page-token", Run: listGCSToken},
		{
			Name: "serve/oci-list-start-inclusive", Leg: servetest.LegOther, Run: listOCIStart,
			Opts: []servetest.Option{servetest.WithProviders(servetest.OCI)},
			Gap:  &servetest.Gap{Issues: []string{"J2"}, Symptom: "InvalidParameter"},
		},
	})
}

// wantListed compares the pages of a listing with the fixture.
func wantListed(op string, pages [][]string, want ...string) error {
	var got []string

	for _, p := range pages {
		if len(p) > listingPage {
			return fmt.Errorf("%w: %s: a page holds %q, want at most %d", errUnexpected, op, p, listingPage)
		}

		got = append(got, p...)
	}

	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: %s listed %q, want %q", errUnexpected, op, got, want)
	}

	return nil
}

func putListingS3(ctx context.Context, inst *servetest.Instance) (*s3.Client, error) {
	c := awsS3(inst)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(listingBucket)}); err != nil {
		return nil, fmt.Errorf("CreateBucket: %w", err)
	}

	for _, k := range listingKeys {
		in := &s3.PutObjectInput{Bucket: aws.String(listingBucket), Key: aws.String(k), Body: strings.NewReader("x")}
		if _, err := c.PutObject(ctx, in); err != nil {
			return nil, fmt.Errorf("PutObject: %w", err)
		}
	}

	return c, nil
}

// listS3Marker pages ListObjects: the marker is the last key or common prefix
// of the page before, and an object key works as one.
func listS3Marker(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := putListingS3(ctx, inst)
	if err != nil {
		return err
	}

	var (
		pages  [][]string
		marker *string
	)

	for {
		out, err := c.ListObjects(ctx, &s3.ListObjectsInput{
			Bucket: aws.String(listingBucket), Delimiter: aws.String("/"), MaxKeys: aws.Int32(listingPage), Marker: marker,
		})
		if err != nil {
			return fmt.Errorf("ListObjects: %w", err)
		}

		var page []string
		for i := range out.Contents {
			page = append(page, aws.ToString(out.Contents[i].Key))
		}

		for _, p := range out.CommonPrefixes {
			page = append(page, aws.ToString(p.Prefix))
		}

		slices.Sort(page)
		pages = append(pages, page)

		if !aws.ToBool(out.IsTruncated) {
			break
		}

		if last := page[len(page)-1]; aws.ToString(out.NextMarker) != last {
			return fmt.Errorf("%w: NextMarker is %q, want the last item %q", errUnexpected, aws.ToString(out.NextMarker), last)
		}

		marker = out.NextMarker
	}

	if err := wantListed("ListObjects", pages, "a", "b", "c", "d/", "e"); err != nil {
		return err
	}

	out, err := c.ListObjects(ctx, &s3.ListObjectsInput{Bucket: aws.String(listingBucket), Marker: aws.String("d/1"), MaxKeys: aws.Int32(1)})
	if err != nil {
		return fmt.Errorf("ListObjects: %w", err)
	}

	if len(out.Contents) != 1 || aws.ToString(out.Contents[0].Key) != "d/2" {
		return fmt.Errorf("%w: marker d/1 listed %v, want d/2", errUnexpected, out.Contents)
	}

	return nil
}

// listS3Token pages ListObjectsV2 by its opaque token. The last object of the
// first page is deleted in between, which moves no other object.
func listS3Token(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := putListingS3(ctx, inst)
	if err != nil {
		return err
	}

	var pages [][]string

	p := s3.NewListObjectsV2Paginator(c, &s3.ListObjectsV2Input{Bucket: aws.String(listingBucket), MaxKeys: aws.Int32(listingPage)})
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("ListObjectsV2: %w", err)
		}

		var page []string
		for i := range out.Contents {
			page = append(page, aws.ToString(out.Contents[i].Key))
		}

		if len(pages) == 0 && len(page) == listingPage {
			if _, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(listingBucket), Key: aws.String(page[1])}); err != nil {
				return fmt.Errorf("DeleteObject: %w", err)
			}
		}

		pages = append(pages, page)
	}

	if err := wantListed("ListObjectsV2", pages, listingKeys...); err != nil {
		return err
	}

	_, err = c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(listingBucket), ContinuationToken: aws.String("not-a-token")})

	return wantAPIError("ListObjectsV2 with a bad token", err, 400, "InvalidArgument")
}

// listBlobMarker pages List Blobs by its marker.
func listBlobMarker(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := azBlobClient(inst)
	if err != nil {
		return err
	}

	if _, err := c.CreateContainer(ctx, listingBucket, nil); err != nil {
		return fmt.Errorf("CreateContainer: %w", err)
	}

	for _, k := range listingKeys {
		if _, err := c.UploadBuffer(ctx, listingBucket, k, []byte("x"), nil); err != nil {
			return fmt.Errorf("UploadBuffer: %w", err)
		}
	}

	var pages [][]string

	p := c.NewListBlobsFlatPager(listingBucket, &azblob.ListBlobsFlatOptions{MaxResults: to.Ptr[int32](listingPage)})
	for p.More() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("ListBlobsFlat: %w", err)
		}

		var page []string
		for _, b := range out.Segment.BlobItems {
			page = append(page, deref(b.Name))
		}

		pages = append(pages, page)
	}

	return wantListed("ListBlobsFlat", pages, listingKeys...)
}

// listGCSToken pages objects.list by its page token.
func listGCSToken(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	b := gcpStorage(t, inst).Bucket(listingBucket)

	if err := b.Create(ctx, defaultProject, nil); err != nil {
		return fmt.Errorf("create bucket: %w", err)
	}

	for _, k := range listingKeys {
		w := b.Object(k).NewWriter(ctx)
		if _, err := w.Write([]byte("x")); err != nil {
			return fmt.Errorf("write object: %w", err)
		}

		if err := w.Close(); err != nil {
			return fmt.Errorf("write object: %w", err)
		}
	}

	var pages [][]string

	pager := iterator.NewPager(b.Objects(ctx, &storage.Query{Delimiter: "/"}), listingPage, "")

	for {
		var attrs []*storage.ObjectAttrs

		next, err := pager.NextPage(&attrs)
		if err != nil {
			return fmt.Errorf("list objects: %w", err)
		}

		var page []string
		for _, a := range attrs {
			page = append(page, a.Prefix+a.Name)
		}

		pages = append(pages, page)

		if next == "" {
			break
		}
	}

	return wantListed("objects.list", pages, "a", "b", "c", "d/", "e")
}

// listOCIStart pages ListObjects: start is an object name and inclusive, and
// nextStartWith is the name of the object the next page begins with.
func listOCIStart(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := ociObjectStorage(inst)
	if err != nil {
		return err
	}

	ns, err := c.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: ociNoRetry()})
	if err != nil {
		return fmt.Errorf("GetNamespace: %w", err)
	}

	if _, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value, RequestMetadata: ociNoRetry(),
		CreateBucketDetails: objectstorage.CreateBucketDetails{Name: common.String(listingBucket), CompartmentId: common.String(config.DefaultTenancyOCID)},
	}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	for _, k := range listingKeys {
		if _, err := c.PutObject(ctx, objectstorage.PutObjectRequest{
			NamespaceName: ns.Value, BucketName: common.String(listingBucket), ObjectName: common.String(k),
			ContentLength: common.Int64(1), PutObjectBody: io.NopCloser(strings.NewReader("x")), RequestMetadata: ociNoRetry(),
		}); err != nil {
			return fmt.Errorf("PutObject: %w", err)
		}
	}

	var pages [][]string

	start := common.String("c")

	for start != nil {
		out, err := c.ListObjects(ctx, objectstorage.ListObjectsRequest{
			NamespaceName: ns.Value, BucketName: common.String(listingBucket),
			Start: start, Limit: common.Int(listingPage), RequestMetadata: ociNoRetry(),
		})
		if err != nil {
			return fmt.Errorf("ListObjects: %w", err)
		}

		var page []string
		for i := range out.Objects {
			page = append(page, deref(out.Objects[i].Name))
		}

		pages, start = append(pages, page), out.NextStartWith

		if len(pages) == 1 && deref(start) != "d/2" {
			return fmt.Errorf("%w: nextStartWith is %q, want the next object's name d/2", errUnexpected, deref(start))
		}
	}

	return wantListed("ListObjects from c", pages, "c", "d/1", "d/2", "e")
}
