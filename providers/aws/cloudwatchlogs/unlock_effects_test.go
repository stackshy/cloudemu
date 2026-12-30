package cloudwatchlogs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// reentrantStore calls back for every exported object. The write test comes
// before: its error is the answer of CreateExportTask.
type reentrantStore struct {
	*s3.Mock
	lifecycletest.Reentrant
}

func (s *reentrantStore) PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, meta map[string]string) error {
	if !strings.HasSuffix(key, "aws-logs-write-test") {
		s.Called(ctx)
	}

	return s.Mock.PutObject(ctx, bucket, key, data, contentType, meta)
}

func TestUnlockEffects(t *testing.T) {
	f := newExportFixture(t, false, exportPolicy)
	store := &reentrantStore{Mock: f.store}
	store.Back = func(ctx context.Context) { _ = f.logs.CancelExportTask(ctx, "none") }
	f.logs.SetExportStore(store)

	base := testEventTime()

	lifecycletest.Deferred(t, &store.Reentrant, func(ctx context.Context) error {
		_, err := f.logs.CreateExportTask(ctx, &driver.CreateExportTaskInput{
			LogGroupName: "g", From: base, To: base.Add(3 * time.Hour), Destination: exportBucket,
		})

		return err
	})
}
