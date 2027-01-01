package ssm_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	awsssm "github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestUnlockEffectsSDK checks that a command's output is in S3 when the
// command is reported.
func TestUnlockEffectsSDK(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{SSM: cloud.SSM, S3: cloud.S3, EC2: cloud.EC2}))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	cfg := sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", "")
	client, vms := awsssm.NewFromConfig(cfg), awsec2.NewFromConfig(cfg)
	objects := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true })

	run, err := vms.RunInstances(ctx, &awsec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
	})
	require.NoError(t, err)

	_, err = objects.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String("out")})
	require.NoError(t, err)

	id := *run.Instances[0].InstanceId
	sent, err := client.SendCommand(ctx, &awsssm.SendCommandInput{
		InstanceIds: []string{id}, DocumentName: aws.String("AWS-RunShellScript"), OutputS3BucketName: aws.String("out"),
		Parameters: map[string][]string{"commands": {"uptime"}},
	})
	require.NoError(t, err)

	got, err := client.GetCommandInvocation(ctx, &awsssm.GetCommandInvocationInput{CommandId: sent.Command.CommandId, InstanceId: aws.String(id)})
	require.NoError(t, err)
	require.Equal(t, "Success", string(got.Status))

	list, err := objects.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: aws.String("out")})
	require.NoError(t, err)
	require.Len(t, list.Contents, 1)
	require.True(t, strings.HasPrefix(*list.Contents[0].Key, *sent.Command.CommandId+"/"+id+"/"), "key %s", *list.Contents[0].Key)
}
