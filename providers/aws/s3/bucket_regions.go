package s3

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// globalEndpointRegion is the region whose endpoint creates buckets anywhere.
const globalEndpointRegion = "us-east-1"

// bucketRegion is the region of a LocationConstraint. "EU" is the name
// eu-west-1 had first.
func bucketRegion(constraint string) string {
	if constraint == "EU" {
		return "eu-west-1"
	}

	return constraint
}

var _ driver.AccountBuckets = (*Mock)(nil)

// ListAccountBuckets implements driver.AccountBuckets.
func (m *Mock) ListAccountBuckets(ctx context.Context) ([]driver.BucketInfo, error) {
	if m.bucketNames == nil {
		return m.ListBuckets(ctx)
	}

	return m.bucketNames.list(), nil
}

// BucketInOtherRegion implements driver.AccountBuckets.
func (m *Mock) BucketInOtherRegion(_ context.Context, name string) (string, error) {
	if m.buckets.Has(name) {
		return "", nil
	}

	b, ok := m.bucketNames.find(name)
	if !ok || b.Region == m.opts.Region {
		return "", nil
	}

	return b.Region, cerrors.NewReason(cerrors.FailedPrecondition, "PermanentRedirect",
		"The bucket you are attempting to access must be addressed using the specified endpoint. "+
			"Please send all future requests to this endpoint.")
}

// checkLocationConstraint refuses a LocationConstraint for another region. Only
// the endpoint of us-east-1 creates buckets elsewhere.
func (m *Mock) checkLocationConstraint(ctx context.Context, constraint string) error {
	endpoint := m.opts.Region
	if req, ok := scope.FromContext(ctx); ok && req.Region != "" {
		endpoint = req.Region // one mock can stand behind the endpoints of all regions
	}

	if constraint == "" || constraint == endpoint || endpoint == globalEndpointRegion {
		return nil
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, "IllegalLocationConstraintException",
		"The %s location constraint is incompatible for the region specific endpoint this request was sent to.", constraint)
}

var _ driver.BucketHeader = (*Mock)(nil)

// HeadBucket implements driver.BucketHeader. A bucket without a recorded region
// is in us-east-1, as an empty LocationConstraint is.
//
//cloudemu:name ListBuckets
func (m *Mock) HeadBucket(_ context.Context, bucket string) (*driver.BucketInfo, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.NewReason(cerrors.NotFound, "NoSuchBucket", "The specified bucket does not exist")
	}

	info := &driver.BucketInfo{Name: bkt.Name, Region: bkt.Region, CreatedAt: bkt.CreatedAt}
	if info.Region == "" {
		info.Region = globalEndpointRegion
	}

	return info, nil
}
