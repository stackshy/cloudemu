package blobstorage_test

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/appendblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/pageblob"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// envFor serves cloud's blobs. It creates no container.
func envFor(t *testing.T, cloud *azureprovider.Provider) *blobEnv {
	t.Helper()

	ts := httptest.NewServer(azureserver.New(azureserver.Drivers{BlobStorage: cloud.BlobStorage}))
	t.Cleanup(ts.Close)

	svc, err := azblob.NewClientWithNoCredential(ts.URL+"/", &azblob.ClientOptions{
		ClientOptions: policy.ClientOptions{Transport: ts.Client(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return &blobEnv{base: ts.URL, tr: ts.Client(), svc: svc}
}

// readBlob returns the bytes and the ETag of a blob.
func (e *blobEnv) readBlob(t *testing.T, name string) (data []byte, etag string) {
	t.Helper()

	resp, err := e.svc.DownloadStream(context.Background(), "ctr1", name, nil)
	if err != nil {
		t.Fatalf("download %s: %v", name, err)
	}
	defer resp.Body.Close()

	data, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return data, string(*resp.ETag)
}

// TestSDKBlobBodiesSurviveProviderRestore writes a block, a page and an
// append blob, restores the provider into a fresh one and reads them there:
// equal bytes and ETags. A metadata-only restore gives empty blobs, and a
// blob of any type takes writes after a restore.
func TestSDKBlobBodiesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAzure()
	e := envFor(t, src)

	if _, err := e.svc.CreateContainer(ctx, "ctr1", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := e.svc.UploadBuffer(ctx, "ctr1", "block", bytes.Repeat([]byte("block"), 1000), nil); err != nil {
		t.Fatal(err)
	}

	pages, err := pageblob.NewClientWithNoCredential(e.base+"/ctr1/page", &pageblob.ClientOptions{ClientOptions: e.options()})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := pages.Create(ctx, 2048, nil); err != nil {
		t.Fatal(err)
	}

	uploadPage(t, ctx, pages, 512, bytes.Repeat([]byte{7}, 512))

	e.appendBlock(t, "first ", true)
	e.appendBlock(t, "second", false)

	names := []string{"block", "page", "append"}

	t.Run("with bodies", func(t *testing.T) {
		restored := envFor(t, restoredAzure(t, src, persist.Options{IncludeBodies: true}))

		for _, name := range names {
			want, wantTag := e.readBlob(t, name)
			if got, tag := restored.readBlob(t, name); !bytes.Equal(got, want) || tag != wantTag {
				t.Errorf("%s: %d bytes, ETag %s; want %d bytes, ETag %s", name, len(got), tag, len(want), wantTag)
			}
		}

		restored.appendBlock(t, " third", false)

		if got, _ := restored.readBlob(t, "append"); string(got) != "first second third" {
			t.Errorf("append after the restore gives %q", got)
		}

		if got, _ := e.readBlob(t, "append"); string(got) != "first second" {
			t.Errorf("the source's append blob is %q now", got)
		}
	})

	t.Run("metadata only", func(t *testing.T) {
		restored := envFor(t, restoredAzure(t, src, persist.Options{}))

		for _, name := range names {
			_, before := e.readBlob(t, name)
			if got, tag := restored.readBlob(t, name); len(got) != 0 || tag == before {
				t.Errorf("%s: %d bytes, ETag %s; want no bytes and an ETag other than %s", name, len(got), tag, before)
			}
		}

		restored.appendBlock(t, "again", false)

		if got, _ := restored.readBlob(t, "append"); string(got) != "again" {
			t.Errorf("append after the restore gives %q", got)
		}
	})
}

func (e *blobEnv) options() policy.ClientOptions {
	return policy.ClientOptions{Transport: e.tr, Retry: policy.RetryOptions{MaxRetries: -1}}
}

// appendBlock appends text to the blob "append", creating it first if asked.
func (e *blobEnv) appendBlock(t *testing.T, text string, create bool) {
	t.Helper()

	c, err := appendblob.NewClientWithNoCredential(e.base+"/ctr1/append", &appendblob.ClientOptions{ClientOptions: e.options()})
	if err != nil {
		t.Fatal(err)
	}

	if create {
		if _, err := c.Create(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := c.AppendBlock(context.Background(), streaming.NopCloser(bytes.NewReader([]byte(text))), nil); err != nil {
		t.Fatalf("AppendBlock: %v", err)
	}
}

// restoredAzure exports src and restores it into a new provider.
func restoredAzure(t *testing.T, src *azureprovider.Provider, opts persist.Options) *azureprovider.Provider {
	t.Helper()

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(context.Background(), from, opts)
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAzure()

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(context.Background(), to, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	return dst
}
