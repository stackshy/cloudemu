package s3_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func clientFor(t *testing.T, cloud *awsprovider.Provider) *awss3.Client {
	t.Helper()

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{S3: cloud.S3}))
	t.Cleanup(ts.Close)

	return awss3.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""), func(o *awss3.Options) { o.UsePathStyle = true })
}

// TestSDKObjectBodiesSurviveProviderRestore exports a provider and restores
// it into a fresh one. With bodies every version reads back with the same
// bytes and ETag; without them the object is empty and says so everywhere.
func TestSDKObjectBodiesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAWS()
	c := clientFor(t, src)

	const bucket = "kept"

	mustCreateBucket(t, c, bucket)
	enableVersioning(t, c, bucket)

	old, live := bytes.Repeat([]byte("old"), 1000), bytes.Repeat([]byte("live"), 1000)

	first, err := c.PutObject(ctx, &awss3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("k"), Body: bytes.NewReader(old)})
	if err != nil {
		t.Fatal(err)
	}

	second, err := c.PutObject(ctx, &awss3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("k"), Body: bytes.NewReader(live)})
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		opts      persist.Options
		old, live []byte
		etags     [2]*string
	}{
		"with bodies":   {persist.Options{IncludeBodies: true}, old, live, [2]*string{first.ETag, second.ETag}},
		"metadata only": {persist.Options{}, nil, nil, [2]*string{aws.String(emptyETag), aws.String(emptyETag)}},
	} {
		t.Run(name, func(t *testing.T) {
			restored := clientFor(t, restoredAWS(t, src, tc.opts))
			checkObject(t, restored, bucket, "k", first.VersionId, tc.old, aws.ToString(tc.etags[0]))
			checkObject(t, restored, bucket, "k", nil, tc.live, aws.ToString(tc.etags[1]))
		})
	}
}

// emptyETag is the ETag of an object with no bytes.
const emptyETag = `"d41d8cd98f00b204e9800998ecf8427e"`

// restoredAWS exports src and restores it into a new provider.
func restoredAWS(t *testing.T, src *awsprovider.Provider, opts persist.Options) *awsprovider.Provider {
	t.Helper()

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(context.Background(), from, opts)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(context.Background(), to, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	return dst
}

func checkObject(t *testing.T, c *awss3.Client, bucket, key string, version *string, want []byte, etag string) {
	t.Helper()

	out, err := c.GetObject(context.Background(), &awss3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: version})
	if err != nil {
		t.Fatalf("GetObject: %v", err)
	}
	defer out.Body.Close()

	var got bytes.Buffer
	if _, err := got.ReadFrom(out.Body); err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got.Bytes(), want) || aws.ToInt64(out.ContentLength) != int64(len(want)) || aws.ToString(out.ETag) != etag {
		t.Errorf("%d bytes, ContentLength %d, ETag %s; want %d bytes and ETag %s",
			got.Len(), aws.ToInt64(out.ContentLength), aws.ToString(out.ETag), len(want), etag)
	}
}
