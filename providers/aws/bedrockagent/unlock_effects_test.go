package bedrockagent

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	s3prov "github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/services/bedrockagent/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type reentrantBucket struct {
	*s3prov.Mock
	lifecycletest.Reentrant
}

func (b *reentrantBucket) ListObjects(ctx context.Context, bucket string, o storagedriver.ListOptions) (*storagedriver.ListResult, error) {
	b.Called(ctx)

	return b.Mock.ListObjects(ctx, bucket, o)
}

func TestUnlockEffects(t *testing.T) {
	ctx := context.Background()
	opts := config.NewOptions()
	m := New(opts)
	bucket := &reentrantBucket{Mock: s3prov.New(opts)}
	m.SetObjectStore(bucket)

	require.NoError(t, bucket.CreateBucket(ctx, "docs"))
	require.NoError(t, bucket.PutObject(ctx, "docs", "a.txt", []byte("hello"), "", nil))

	kb := mustKB(t, m, "kb")
	ds, err := m.CreateDataSource(ctx, driver.DataSourceConfig{
		KnowledgeBaseID: kb.ID, Name: "s3",
		DataSourceConfiguration: []byte(`{"type":"S3","s3Configuration":{"bucketArn":"arn:aws:s3:::docs"}}`),
	})
	require.NoError(t, err)

	// While the job reads S3 it runs: a second one is refused.
	bucket.Back = func(ctx context.Context) {
		_, err := m.StartIngestionJob(ctx, kb.ID, ds.ID, "")
		assert.True(t, cerrors.IsFailedPrecondition(err), "second job: %v", err)
	}

	lifecycletest.Returns(t, &bucket.Reentrant, func(ctx context.Context) error {
		job, err := m.StartIngestionJob(ctx, kb.ID, ds.ID, "")
		if err == nil {
			assert.Equal(t, driver.IngestionJobComplete, job.Status)
			assert.EqualValues(t, 1, job.Statistics.NumberOfNewDocumentsIndexed)
		}

		return err
	})

	// A job stopped while it reads S3 indexes nothing.
	require.NoError(t, bucket.PutObject(ctx, "docs", "b.txt", []byte("more"), "", nil))

	bucket.Back = func(ctx context.Context) {
		jobs, _, err := m.ListIngestionJobs(ctx, driver.ListIngestionJobsInput{KnowledgeBaseID: kb.ID, DataSourceID: ds.ID})
		assert.NoError(t, err)

		for i := range jobs {
			if jobs[i].Status == driver.IngestionJobInProgress {
				_, err = m.StopIngestionJob(ctx, kb.ID, ds.ID, jobs[i].ID)
				assert.NoError(t, err)
			}
		}
	}

	lifecycletest.Returns(t, &bucket.Reentrant, func(ctx context.Context) error {
		job, err := m.StartIngestionJob(ctx, kb.ID, ds.ID, "")
		if err == nil {
			assert.Equal(t, driver.IngestionJobStopped, job.Status)
		}

		return err
	})
	assert.Len(t, m.IndexedDocuments(kb.ID), 1)
}
