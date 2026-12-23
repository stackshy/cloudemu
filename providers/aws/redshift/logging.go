package redshift

import (
	"context"
	"regexp"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	logDestinationS3         = "s3"
	logDestinationCloudWatch = "cloudwatch"
	maxS3KeyPrefixLen        = 256
)

// s3BucketName is the S3 bucket naming rule: 3 to 63 lowercase letters, digits,
// dots and hyphens, starting and ending with a letter or digit.
var s3BucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// s3KeyPrefix is the character set the API reference gives for S3KeyPrefix.
var s3KeyPrefix = regexp.MustCompile(`^[\p{L}\p{Z}\p{N}_.:/=+\\\-@]*$`)

//nolint:gochecknoglobals // static lookup table
var logExportTypes = map[string]struct{}{"connectionlog": {}, "useractivitylog": {}, "userlog": {}}

// LoggingStatus is a cluster's audit logging configuration. cloudemu runs no
// queries, so it never writes log files and reports no delivery times.
type LoggingStatus struct {
	Enabled         bool
	DestinationType string
	BucketName      string
	S3KeyPrefix     string
	LogExports      []string
}

// BucketLookup reports whether an S3 bucket exists.
type BucketLookup interface {
	BucketExists(name string) bool
}

// SetBucketLookup wires the S3 mock in, so EnableLogging can check its bucket.
// Without it only the bucket name is checked.
func (m *Mock) SetBucketLookup(b BucketLookup) {
	m.buckets = b
}

// EnableLogging turns on audit logging for a cluster, replacing any earlier
// configuration. The destination defaults to S3.
func (m *Mock) EnableLogging(_ context.Context, id string, in *LoggingStatus) (*LoggingStatus, error) {
	status := *in
	status.DestinationType = orDefault(in.DestinationType, logDestinationS3)

	for _, export := range in.LogExports {
		if _, ok := logExportTypes[export]; !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid LogExports value %q", export)
		}
	}

	if err := m.validateLogDestination(&status); err != nil {
		return nil, err
	}

	status.Enabled = true
	status.LogExports = cloneStrings(in.LogExports)

	return m.setLogging(id, &status)
}

// DisableLogging turns off audit logging for a cluster.
func (m *Mock) DisableLogging(_ context.Context, id string) (*LoggingStatus, error) {
	return m.setLogging(id, &LoggingStatus{})
}

// DescribeLoggingStatus returns a cluster's audit logging configuration.
func (m *Mock) DescribeLoggingStatus(_ context.Context, id string) (*LoggingStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.clusters.Has(id) {
		return nil, errClusterNotFound(id)
	}

	out, _ := m.logging.Get(id)
	out.LogExports = cloneStrings(out.LogExports)

	return &out, nil
}

func (m *Mock) validateLogDestination(in *LoggingStatus) error {
	switch in.DestinationType {
	case logDestinationS3:
		return m.validateLogBucket(in)
	case logDestinationCloudWatch:
		if len(in.LogExports) == 0 {
			return cerrors.New(cerrors.InvalidArgument, "LogExports is required when LogDestinationType is cloudwatch")
		}

		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "invalid LogDestinationType %q", in.DestinationType)
	}
}

func (m *Mock) validateLogBucket(in *LoggingStatus) error {
	if !s3BucketName.MatchString(in.BucketName) {
		return newFault(cerrors.InvalidArgument, "InvalidS3BucketNameFault",
			"the S3 bucket name %q is invalid", in.BucketName)
	}

	if utf8.RuneCountInString(in.S3KeyPrefix) > maxS3KeyPrefixLen || !s3KeyPrefix.MatchString(in.S3KeyPrefix) {
		return newFault(cerrors.InvalidArgument, "InvalidS3KeyPrefixFault", "the S3 key prefix %q is invalid", in.S3KeyPrefix)
	}

	if m.buckets != nil && !m.buckets.BucketExists(in.BucketName) {
		return newFault(cerrors.NotFound, "BucketNotFoundFault", "could not find the S3 bucket %q", in.BucketName)
	}

	return nil
}

// setLogging stores the configuration of an available cluster. A disabled one
// is stored as no row at all.
func (m *Mock) setLogging(id string, status *LoggingStatus) (*LoggingStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := m.availableClusterLocked(id); err != nil {
		return nil, err
	}

	if status.Enabled {
		m.logging.Set(id, *status)
	} else {
		m.logging.Delete(id)
	}

	out := *status
	out.LogExports = cloneStrings(status.LogExports)

	return &out, nil
}

// availableClusterLocked returns a cluster that a client sees as available.
// The caller holds m.mu.
func (m *Mock) availableClusterLocked(id string) (rdbdriver.Cluster, error) {
	cluster, ok := m.clusters.Get(id)
	if !ok {
		return cluster, errClusterNotFound(id)
	}

	if state := m.settleClusterState(id, cluster.State); state != rdbdriver.StateAvailable {
		return cluster, cerrors.Newf(cerrors.FailedPrecondition,
			"Redshift cluster %q is in state %q; it must be %q", id, state, rdbdriver.StateAvailable)
	}

	return cluster, nil
}
