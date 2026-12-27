package driver

import (
	"context"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// The errors of the bucket metrics configurations.
var (
	// ErrNoMetricsConfiguration: the bucket has no configuration with that id.
	// S3 answers 404 NoSuchConfiguration.
	ErrNoMetricsConfiguration = cerrors.NewReason(cerrors.NotFound, "NoSuchConfiguration", "The specified configuration does not exist.")
	// ErrTooManyMetricsConfigurations: the bucket holds the 1,000
	// configurations it can have. S3 answers 400 TooManyConfigurations.
	ErrTooManyMetricsConfigurations = cerrors.NewReason(cerrors.ResourceExhausted, "TooManyConfigurations",
		"You are attempting to create a new configuration but have already reached the 1,000-configuration limit.")
)

// MetricsConfiguration is one CloudWatch request metrics configuration of an
// S3 bucket. A nil Filter covers every request to the bucket.
type MetricsConfiguration struct {
	ID     string
	Filter *MetricsFilter
}

// MetricsFilter limits a MetricsConfiguration to the requests for objects that
// match every part that is set. A nil Prefix is not set; an empty one matches
// every key.
type MetricsFilter struct {
	Prefix         *string
	Tags           map[string]string
	AccessPointARN string
}

// MetricsBucket is an OPTIONAL S3-specific capability (discovered by type
// assertion): the request metrics configurations of a bucket.
type MetricsBucket interface {
	// PutBucketMetricsConfiguration adds cfg, or replaces the one with its ID.
	// id is the ID the request names; it must be the one of cfg.
	PutBucketMetricsConfiguration(ctx context.Context, bucket, id string, cfg MetricsConfiguration) error
	// GetBucketMetricsConfiguration returns ErrNoMetricsConfiguration for an unknown id.
	GetBucketMetricsConfiguration(ctx context.Context, bucket, id string) (*MetricsConfiguration, error)
	// DeleteBucketMetricsConfiguration returns ErrNoMetricsConfiguration for an unknown id.
	DeleteBucketMetricsConfiguration(ctx context.Context, bucket, id string) error
	// ListBucketMetricsConfigurations returns the configurations by ID.
	ListBucketMetricsConfigurations(ctx context.Context, bucket string) ([]MetricsConfiguration, error)
}

// RequestResult is how a request to a bucket ended.
type RequestResult struct {
	Status int
	// BytesReceived and BytesSent are the sizes of the request and response
	// bodies.
	BytesReceived, BytesSent int64
	// FirstByte and Total are how long the first response byte and the whole
	// response took.
	FirstByte, Total time.Duration
	// CopySource is the object a CopyObject reads. It is empty for the other
	// operations.
	CopySource CopySource
}

// RequestMetricsRecorder is an OPTIONAL S3-specific capability (discovered by
// type assertion): it takes how every request to a bucket ended.
type RequestMetricsRecorder interface {
	// RecordRequestMetrics takes the result of one request, a refused one included.
	// op is the S3 API operation, and key is empty for a bucket-level one.
	RecordRequestMetrics(ctx context.Context, bucket, key, op string, res RequestResult)
}
