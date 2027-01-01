package s3

import (
	"context"
	"maps"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var (
	_ driver.MetricsBucket          = (*Mock)(nil)
	_ driver.RequestMetricsRecorder = (*Mock)(nil)
)

// maxMetricsConfigurations is how many metrics configurations a bucket holds.
// https://docs.aws.amazon.com/AmazonS3/latest/API/API_PutBucketMetricsConfiguration.html
const maxMetricsConfigurations = 1000

// metricsConfigID is the format of a configuration ID.
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/metrics-configurations.html
var metricsConfigID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// PutBucketMetricsConfiguration implements driver.MetricsBucket.
func (m *Mock) PutBucketMetricsConfiguration(_ context.Context, bucket, id string, cfg driver.MetricsConfiguration) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	if cfg.ID != id {
		return cerrors.New(cerrors.InvalidArgument, "Metrics configuration ID in the request does not match the document")
	}

	if !metricsConfigID.MatchString(id) {
		return cerrors.New(cerrors.InvalidArgument, "Invalid ID for metrics configuration")
	}

	cfg = copyMetricsConfiguration(cfg)

	return bkt.config.Mutate(func(c *bucketConfig) error {
		i, found := findMetricsConfiguration(c.metrics, cfg.ID)

		switch {
		case found:
			// Clones share the slice, so replace it.
			c.metrics = slices.Clone(c.metrics)
			c.metrics[i] = cfg
		case len(c.metrics) >= maxMetricsConfigurations:
			return driver.ErrTooManyMetricsConfigurations
		default:
			c.metrics = slices.Insert(slices.Clone(c.metrics), i, cfg)
		}

		return nil
	})
}

// GetBucketMetricsConfiguration implements driver.MetricsBucket.
func (m *Mock) GetBucketMetricsConfiguration(_ context.Context, bucket, id string) (*driver.MetricsConfiguration, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	configs := bkt.config.Load().metrics

	i, found := findMetricsConfiguration(configs, id)
	if !found {
		return nil, driver.ErrNoMetricsConfiguration
	}

	cfg := copyMetricsConfiguration(configs[i])

	return &cfg, nil
}

// DeleteBucketMetricsConfiguration implements driver.MetricsBucket.
func (m *Mock) DeleteBucketMetricsConfiguration(_ context.Context, bucket, id string) error {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	return bkt.config.Mutate(func(c *bucketConfig) error {
		i, found := findMetricsConfiguration(c.metrics, id)
		if !found {
			return driver.ErrNoMetricsConfiguration
		}

		c.metrics = slices.Delete(slices.Clone(c.metrics), i, i+1)

		return nil
	})
}

// ListBucketMetricsConfigurations implements driver.MetricsBucket.
func (m *Mock) ListBucketMetricsConfigurations(_ context.Context, bucket string) ([]driver.MetricsConfiguration, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	configs := slices.Clone(bkt.config.Load().metrics)
	for i := range configs {
		configs[i] = copyMetricsConfiguration(configs[i])
	}

	return configs, nil
}

// findMetricsConfiguration returns the place of id in configs, which are
// sorted by ID.
func findMetricsConfiguration(configs []driver.MetricsConfiguration, id string) (int, bool) {
	return slices.BinarySearchFunc(configs, id, func(c driver.MetricsConfiguration, id string) int {
		return strings.Compare(c.ID, id)
	})
}

func copyMetricsConfiguration(cfg driver.MetricsConfiguration) driver.MetricsConfiguration {
	if cfg.Filter == nil {
		return cfg
	}

	f := *cfg.Filter
	f.Tags = maps.Clone(f.Tags)

	if f.Prefix != nil {
		prefix := *f.Prefix
		f.Prefix = &prefix
	}

	cfg.Filter = &f

	return cfg
}
