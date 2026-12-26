package gcs_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"cloud.google.com/go/storage"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	gcpprovider "github.com/stackshy/cloudemu/v2/providers/gcp"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func clientFor(t *testing.T, cloud *gcpprovider.Provider) *storage.Client {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloud.GCS}))
	t.Cleanup(ts.Close)

	c, err := storage.NewClient(context.Background(), sdkconfig.GCP(ts.URL+"/storage/v1/", ts.Client(), "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// TestSDKObjectBodiesSurviveProviderRestore exports a provider and restores
// it into a fresh one. With bodies the object reads back with the same bytes,
// ETag and checksums; without them it is an empty object.
func TestSDKObjectBodiesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewGCP()
	b := mustCreateBucket(t, ctx, clientFor(t, src), "kept")
	data := bytes.Repeat([]byte("object"), 5000)

	putObject(t, ctx, b, "k", "text/plain", data, nil)
	putObject(t, ctx, b, "empty", "text/plain", nil, nil)

	attrs := func(b *storage.BucketHandle, key string) *storage.ObjectAttrs {
		a, err := b.Object(key).Attrs(ctx)
		if err != nil {
			t.Fatalf("Attrs %s: %v", key, err)
		}

		return a
	}

	for name, tc := range map[string]struct {
		opts persist.Options
		want []byte
		sums *storage.ObjectAttrs
	}{
		"with bodies":   {persist.Options{IncludeBodies: true}, data, attrs(b, "k")},
		"metadata only": {persist.Options{}, nil, attrs(b, "empty")},
	} {
		t.Run(name, func(t *testing.T) {
			restored := clientFor(t, restoredGCP(t, src, tc.opts)).Bucket("kept")

			if got := readObject(t, ctx, restored, "k"); !bytes.Equal(got, tc.want) {
				t.Errorf("%d bytes, want %d", len(got), len(tc.want))
			}

			a := attrs(restored, "k")
			if a.Size != int64(len(tc.want)) || a.CRC32C != tc.sums.CRC32C || !bytes.Equal(a.MD5, tc.sums.MD5) {
				t.Errorf("size %d, crc32c %d, md5 %x; want %d, %d, %x",
					a.Size, a.CRC32C, a.MD5, len(tc.want), tc.sums.CRC32C, tc.sums.MD5)
			}

			if name == "with bodies" && a.Etag != tc.sums.Etag {
				t.Errorf("etag %s, want %s", a.Etag, tc.sums.Etag)
			}
		})
	}
}

// restoredGCP exports src and restores it into a new provider.
func restoredGCP(t *testing.T, src *gcpprovider.Provider, opts persist.Options) *gcpprovider.Provider {
	t.Helper()

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(context.Background(), from, opts)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewGCP()

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(context.Background(), to, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	return dst
}
