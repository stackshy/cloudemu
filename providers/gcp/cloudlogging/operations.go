package cloudlogging

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// CreateBucketAsync creates a bucket and records the completed operation.
//
//cloudemu:operation lro
func (m *Mock) CreateBucketAsync(ctx context.Context, project, location string, bucket *driver.LogBucket) (*driver.LogBucket, error) {
	return m.CreateBucket(ctx, project, location, bucket)
}

// UpdateBucketAsync updates a bucket and records the completed operation.
//
//cloudemu:operation lro
func (m *Mock) UpdateBucketAsync(
	ctx context.Context, project, location, name string, update *driver.BucketUpdate,
) (*driver.LogBucket, error) {
	return m.UpdateBucket(ctx, project, location, name, update)
}

func (m *Mock) createBucketAsyncOperation(
	_ context.Context, project, _ string, _, out *driver.LogBucket,
) (opdriver.Start, bool) {
	return m.bucketOperation(project, "create", out)
}

func (m *Mock) updateBucketAsyncOperation(
	_ context.Context, project, _, _ string, _ *driver.BucketUpdate, out *driver.LogBucket,
) (opdriver.Start, bool) {
	return m.bucketOperation(project, "update", out)
}

// Keep the bucket as it was when this operation finished, even after a later update or delete.
func (m *Mock) bucketOperation(project, verb string, b *driver.LogBucket) (opdriver.Start, bool) {
	result, err := json.Marshal(b)
	if err != nil {
		return opdriver.Start{}, false
	}

	parent := parentName(project) + "/locations/" + b.Location
	id := driver.BucketOperationPrefix + idgen.GCPOperationID(m.opts.Clock.Now())

	return opdriver.Start{
		Name: parent + "/operations/" + id, Parent: parent, Service: driver.BucketOperationService,
		Type: verb, Target: parent + "/buckets/" + b.Name, Result: result,
	}, true
}
