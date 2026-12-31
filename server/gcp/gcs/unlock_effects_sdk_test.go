package gcs_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// slowDeleteEngine is a storage engine whose Delete waits for release.
type slowDeleteEngine struct {
	config.StorageEngine

	deleting, release chan struct{}
}

func (slowDeleteEngine) Put(context.Context, config.StorageObject) error { return nil }

func (slowDeleteEngine) Get(context.Context, config.StorageRef) (config.StorageObject, error) {
	return config.StorageObject{Data: []byte("x")}, nil
}

func (e slowDeleteEngine) Delete(context.Context, config.StorageRef) error {
	close(e.deleting)
	<-e.release

	return nil
}

// TestUnlockEffectsSDK checks that an engine that is slow to drop an object's
// bytes holds up no other object of the bucket.
func TestUnlockEffectsSDK(t *testing.T) {
	eng := slowDeleteEngine{deleting: make(chan struct{}), release: make(chan struct{})}
	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"), config.WithStorageEngine(eng))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Storage: cloud.GCS}))
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client, err := storage.NewClient(ctx, option.WithEndpoint(ts.URL+"/storage/v1/"), option.WithoutAuthentication(),
		option.WithHTTPClient(ts.Client()))
	require.NoError(t, err)

	t.Cleanup(func() { _ = client.Close() })

	bucket := client.Bucket("bucket1")
	// A soft-deleted object would keep its bytes.
	require.NoError(t, bucket.Create(ctx, "demo", &storage.BucketAttrs{SoftDeletePolicy: &storage.SoftDeletePolicy{}}))

	put := func(key string) error {
		w := bucket.Object(key).NewWriter(ctx)
		_, _ = w.Write([]byte("x"))

		return w.Close()
	}
	require.NoError(t, put("gone"))

	deleted := make(chan error, 1)
	go func() { deleted <- bucket.Object("gone").Delete(ctx) }()

	select {
	case <-eng.deleting:
	case <-ctx.Done():
		require.FailNow(t, "the engine was not asked to delete the bytes")
	}

	require.NoError(t, put("other"))
	close(eng.release)
	require.NoError(t, <-deleted)

	_, err = bucket.Object("gone").Attrs(ctx)
	require.ErrorIs(t, err, storage.ErrObjectNotExist)
}
