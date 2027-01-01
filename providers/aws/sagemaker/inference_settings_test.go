package sagemaker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/sagemaker/driver"
)

// TestInferenceSettingsAreKept: a model keeps its network settings and an
// endpoint config its key and data capture, as copies.
func TestInferenceSettingsAreKept(t *testing.T) {
	m := newTestMock()
	vpc := &driver.VPCConfig{SecurityGroupIDs: []string{"sg-1"}, Subnets: []string{"subnet-1"}}
	capture := &driver.DataCaptureConfig{EnableCapture: true, InitialSamplingPercentage: 25, DestinationS3URI: "s3://b", CaptureModes: []string{"Input"}}

	_, err := m.CreateModel(t.Context(), driver.ModelConfig{ModelName: "m", NetworkIsolation: true, VPC: vpc})
	require.NoError(t, err)
	_, err = m.CreateEndpointConfig(t.Context(), driver.EndpointConfigSpec{
		ConfigName: "c", KMSKeyID: "key-1", DataCapture: capture,
		ProductionVariants: []driver.ProductionVariant{{VariantName: "v", ModelName: "m", InstanceType: "ml.m5.large", InitialInstanceCount: 1}},
	})
	require.NoError(t, err)

	vpc.Subnets[0], capture.CaptureModes[0] = "changed", "changed"

	model, err := m.DescribeModel(t.Context(), "m")
	require.NoError(t, err)
	assert.True(t, model.NetworkIsolation)
	assert.Equal(t, []string{"subnet-1"}, model.VPC.Subnets)

	cfg, err := m.DescribeEndpointConfig(t.Context(), "c")
	require.NoError(t, err)
	assert.Equal(t, "key-1", cfg.KMSKeyID)
	assert.Equal(t, 25, cfg.DataCapture.InitialSamplingPercentage)
	assert.Equal(t, []string{"Input"}, cfg.DataCapture.CaptureModes)
}
