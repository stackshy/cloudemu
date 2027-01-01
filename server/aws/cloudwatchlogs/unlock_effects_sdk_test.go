package cloudwatchlogs_test

import (
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cwl "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	cwltypes "github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

// TestUnlockEffectsSDK checks that the objects of an export are in the bucket
// when CreateExportTask answers.
func TestUnlockEffectsSDK(t *testing.T) {
	logs, objects := newLogsS3Clients(t)
	ctx, group, stream := context.Background(), aws.String("g"), aws.String("s")
	now := time.Now()

	_, err := objects.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("sdk-exp")})
	require.NoError(t, err)

	_, err = objects.PutBucketPolicy(ctx, &awss3.PutBucketPolicyInput{Bucket: aws.String("sdk-exp"), Policy: aws.String(sdkExportPolicy)})
	require.NoError(t, err)

	_, err = logs.CreateLogGroup(ctx, &cwl.CreateLogGroupInput{LogGroupName: group})
	require.NoError(t, err)

	_, err = logs.CreateLogStream(ctx, &cwl.CreateLogStreamInput{LogGroupName: group, LogStreamName: stream})
	require.NoError(t, err)

	_, err = logs.PutLogEvents(ctx, &cwl.PutLogEventsInput{LogGroupName: group, LogStreamName: stream, LogEvents: []cwltypes.InputLogEvent{
		{Timestamp: aws.Int64(now.UnixMilli()), Message: aws.String("hello")},
	}})
	require.NoError(t, err)

	_, err = logs.CreateExportTask(ctx, &cwl.CreateExportTaskInput{
		LogGroupName: group, Destination: aws.String("sdk-exp"), DestinationPrefix: aws.String("out"),
		From: aws.Int64(now.Add(-time.Minute).UnixMilli()), To: aws.Int64(now.Add(time.Minute).UnixMilli()),
	})
	require.NoError(t, err)

	list, err := objects.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: aws.String("sdk-exp"), Prefix: aws.String("out/")})
	require.NoError(t, err)

	found := false
	for _, o := range list.Contents {
		found = found || *o.Key != "out/aws-logs-write-test"
	}

	require.True(t, found, "no exported object in %d", len(list.Contents))
}
