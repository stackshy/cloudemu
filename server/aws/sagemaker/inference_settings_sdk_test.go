package sagemaker_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssm "github.com/aws/aws-sdk-go-v2/service/sagemaker"
	smtypes "github.com/aws/aws-sdk-go-v2/service/sagemaker/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSDKInferenceSettingsAreKept(t *testing.T) {
	url := newServer(t)
	c := awssm.NewFromConfig(newCfg(t), func(o *awssm.Options) { o.BaseEndpoint = aws.String(url) })
	vpc := &smtypes.VpcConfig{SecurityGroupIds: []string{"sg-1"}, Subnets: []string{"subnet-1"}}
	capture := &smtypes.DataCaptureConfig{
		EnableCapture: aws.Bool(true), InitialSamplingPercentage: aws.Int32(25), DestinationS3Uri: aws.String("s3://b/capture"), KmsKeyId: aws.String("key-2"),
		CaptureOptions:           []smtypes.CaptureOption{{CaptureMode: smtypes.CaptureModeInput}, {CaptureMode: smtypes.CaptureModeOutput}},
		CaptureContentTypeHeader: &smtypes.CaptureContentTypeHeader{CsvContentTypes: []string{"text/csv"}},
	}

	_, err := c.CreateModel(t.Context(), &awssm.CreateModelInput{
		ModelName: aws.String("m"), ExecutionRoleArn: aws.String("arn:aws:iam::123456789012:role/r"),
		PrimaryContainer: &smtypes.ContainerDefinition{Image: aws.String("img")}, EnableNetworkIsolation: aws.Bool(true), VpcConfig: vpc,
	})
	require.NoError(t, err)
	_, err = c.CreateEndpointConfig(t.Context(), &awssm.CreateEndpointConfigInput{
		EndpointConfigName: aws.String("c"), KmsKeyId: aws.String("key-1"), DataCaptureConfig: capture,
		ProductionVariants: []smtypes.ProductionVariant{{
			VariantName: aws.String("v"), ModelName: aws.String("m"), InstanceType: smtypes.ProductionVariantInstanceTypeMlM5Large, InitialInstanceCount: aws.Int32(1),
		}},
	})
	require.NoError(t, err)

	model, err := c.DescribeModel(t.Context(), &awssm.DescribeModelInput{ModelName: aws.String("m")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(model.EnableNetworkIsolation))
	assert.Equal(t, vpc, model.VpcConfig)

	cfg, err := c.DescribeEndpointConfig(t.Context(), &awssm.DescribeEndpointConfigInput{EndpointConfigName: aws.String("c")})
	require.NoError(t, err)
	assert.Equal(t, "key-1", aws.ToString(cfg.KmsKeyId))
	assert.Equal(t, capture, cfg.DataCaptureConfig)
}
