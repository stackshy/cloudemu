package redshift

import (
	"context"
	"testing"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type fakeBuckets map[string]bool

func (f fakeBuckets) BucketExists(name string) bool { return f[name] }

func TestAuditLogging(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	m.SetBucketLookup(fakeBuckets{"logs": true})

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)

	got, err := m.EnableLogging(ctx, "c1", &rdbdriver.RedshiftLoggingStatus{BucketName: "logs", S3KeyPrefix: "audit/"})
	requireNoError(t, err)
	assertEqual(t, true, got.Enabled)
	assertEqual(t, "s3", got.DestinationType)

	// The configuration follows a rename.
	_, err = m.ModifyCluster(ctx, "c1", rdbdriver.ModifyInstanceInput{NewClusterID: "c2"})
	requireNoError(t, err)

	got, err = m.DescribeLoggingStatus(ctx, "c2")
	requireNoError(t, err)
	assertEqual(t, "audit/", got.S3KeyPrefix)

	// CloudWatch replaces the S3 configuration.
	exports := []string{"userlog"}
	_, err = m.EnableLogging(ctx, "c2", &rdbdriver.RedshiftLoggingStatus{DestinationType: "cloudwatch", LogExports: exports})
	requireNoError(t, err)

	exports[0] = "changed"

	got, err = m.DescribeLoggingStatus(ctx, "c2")
	requireNoError(t, err)
	assertEqual(t, "", got.BucketName)
	assertEqual(t, "userlog", got.LogExports[0])

	got, err = m.DisableLogging(ctx, "c2")
	requireNoError(t, err)
	assertEqual(t, false, got.Enabled)

	// A new cluster with a deleted cluster's name starts without logging.
	_, err = m.EnableLogging(ctx, "c2", &rdbdriver.RedshiftLoggingStatus{BucketName: "logs"})
	requireNoError(t, err)
	requireNoError(t, m.DeleteCluster(ctx, "c2"))
	_, err = m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c2"})
	requireNoError(t, err)

	got, err = m.DescribeLoggingStatus(ctx, "c2")
	requireNoError(t, err)
	assertEqual(t, false, got.Enabled)
}

func TestAuditLoggingErrors(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()
	m.SetBucketLookup(fakeBuckets{"logs": true})

	_, err := m.CreateCluster(ctx, rdbdriver.ClusterConfig{ID: "c1"})
	requireNoError(t, err)

	_, err = m.EnableLogging(ctx, "c1", &rdbdriver.RedshiftLoggingStatus{BucketName: "missing"})
	requireFault(t, err, "BucketNotFoundFault")
	_, err = m.EnableLogging(ctx, "c1", &rdbdriver.RedshiftLoggingStatus{BucketName: "Bad_Name"})
	requireFault(t, err, "InvalidS3BucketNameFault")
	_, err = m.EnableLogging(ctx, "c1", &rdbdriver.RedshiftLoggingStatus{BucketName: "logs", S3KeyPrefix: "a\"b"})
	requireFault(t, err, "InvalidS3KeyPrefixFault")

	for _, in := range []rdbdriver.RedshiftLoggingStatus{
		{DestinationType: "tape"}, {DestinationType: "cloudwatch"},
		{DestinationType: "cloudwatch", LogExports: []string{"nope"}},
	} {
		_, err = m.EnableLogging(ctx, "c1", &in)
		assertError(t, err, true)
	}

	_, err = m.EnableLogging(ctx, "nope", &rdbdriver.RedshiftLoggingStatus{BucketName: "logs"})
	assertError(t, err, true)

	// A paused cluster cannot be changed.
	_, err = m.PauseCluster(ctx, "c1")
	requireNoError(t, err)
	_, err = m.EnableLogging(ctx, "c1", &rdbdriver.RedshiftLoggingStatus{BucketName: "logs"})
	assertError(t, err, true)
}
