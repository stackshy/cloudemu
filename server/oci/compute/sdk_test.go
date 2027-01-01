package compute_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// sdkConfig is an oci-go-sdk configuration provider with a throwaway key; the
// emulator does not verify request signatures.
func sdkConfig(t *testing.T) common.ConfigurationProvider {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	return common.NewRawConfigurationProvider(
		config.DefaultTenancyOCID, "ocid1.user.oc1..sdk", "us-ashburn-1", "aa:bb", string(keyPEM), nil)
}

// sdkClients are the oci-go-sdk core clients pointed at a full OCI server.
type sdkClients struct {
	compute core.ComputeClient
	storage core.BlockstorageClient
	network core.VirtualNetworkClient
}

func newSDKClients(t *testing.T) sdkClients {
	t.Helper()

	return sdkClientsFor(t, ociprovider.New())
}

// sdkClientsFor serves cloud and returns its clients.
func sdkClientsFor(t *testing.T, cloud *ociprovider.Provider) sdkClients {
	t.Helper()

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	cp := sdkConfig(t)

	compute, err := core.NewComputeClientWithConfigurationProvider(cp)
	require.NoError(t, err)
	compute.Host = ts.URL

	storage, err := core.NewBlockstorageClientWithConfigurationProvider(cp)
	require.NoError(t, err)
	storage.Host = ts.URL

	network, err := core.NewVirtualNetworkClientWithConfigurationProvider(cp)
	require.NoError(t, err)
	network.Host = ts.URL

	return sdkClients{compute: compute, storage: storage, network: network}
}

// launch launches an instance into a new subnet.
func (c sdkClients) launch(t *testing.T) core.Instance {
	t.Helper()

	ctx := context.Background()
	compartment := common.String(config.DefaultTenancyOCID)

	vcn, err := c.network.CreateVcn(ctx, core.CreateVcnRequest{CreateVcnDetails: core.CreateVcnDetails{
		CompartmentId: compartment, CidrBlock: common.String("10.0.0.0/16"),
	}})
	require.NoError(t, err)

	subnet, err := c.network.CreateSubnet(ctx, core.CreateSubnetRequest{CreateSubnetDetails: core.CreateSubnetDetails{
		CompartmentId: compartment, VcnId: vcn.Id, CidrBlock: common.String("10.0.1.0/24"),
	}})
	require.NoError(t, err)

	images, err := c.compute.ListImages(ctx, core.ListImagesRequest{CompartmentId: compartment})
	require.NoError(t, err)
	require.NotEmpty(t, images.Items)

	launched, err := c.compute.LaunchInstance(ctx, core.LaunchInstanceRequest{
		LaunchInstanceDetails: core.LaunchInstanceDetails{
			CompartmentId:      compartment,
			AvailabilityDomain: common.String("cloudemu:US-ASHBURN-1-AD-1"),
			DisplayName:        common.String("sdk-web"),
			Shape:              common.String("VM.Standard.E4.Flex"),
			ShapeConfig: &core.LaunchInstanceShapeConfigDetails{
				Ocpus: common.Float32(2), MemoryInGBs: common.Float32(32),
			},
			SourceDetails:     core.InstanceSourceViaImageDetails{ImageId: images.Items[0].Id},
			CreateVnicDetails: &core.CreateVnicDetails{SubnetId: subnet.Id},
		},
	})
	require.NoError(t, err)

	return launched.Instance
}

// attachISCSI creates a volume and attaches it to instance over iSCSI.
func (c sdkClients) attachISCSI(t *testing.T, instance core.Instance) core.IScsiVolumeAttachment {
	t.Helper()

	ctx := context.Background()

	vol, err := c.storage.CreateVolume(ctx, core.CreateVolumeRequest{CreateVolumeDetails: core.CreateVolumeDetails{
		CompartmentId: instance.CompartmentId, AvailabilityDomain: instance.AvailabilityDomain, SizeInGBs: common.Int64(100),
	}})
	require.NoError(t, err)

	attached, err := c.compute.AttachVolume(ctx, core.AttachVolumeRequest{
		AttachVolumeDetails: core.AttachIScsiVolumeDetails{InstanceId: instance.Id, VolumeId: vol.Id},
	})
	require.NoError(t, err)

	iscsi, ok := attached.VolumeAttachment.(core.IScsiVolumeAttachment)
	require.True(t, ok, "got %T", attached.VolumeAttachment)
	require.NotNil(t, iscsi.Ipv4)

	return iscsi
}

func TestComputeSDKRoundTrip(t *testing.T) {
	c := newSDKClients(t)
	ctx := context.Background()

	launched := c.launch(t)
	assert.Equal(t, core.InstanceLifecycleStateRunning, launched.LifecycleState)

	id := launched.Id

	got, err := c.compute.GetInstance(ctx, core.GetInstanceRequest{InstanceId: id})
	require.NoError(t, err)
	assert.Equal(t, "sdk-web", *got.DisplayName)
	assert.InDelta(t, 2.0, *got.ShapeConfig.Ocpus, 0.001)

	for _, step := range []struct {
		action core.InstanceActionActionEnum
		want   core.InstanceLifecycleStateEnum
	}{
		{core.InstanceActionActionStop, core.InstanceLifecycleStateStopped},
		{core.InstanceActionActionStart, core.InstanceLifecycleStateRunning},
	} {
		resp, err := c.compute.InstanceAction(ctx, core.InstanceActionRequest{InstanceId: id, Action: step.action})
		require.NoError(t, err)
		assert.Equal(t, step.want, resp.LifecycleState, step.action)
	}

	iscsi := c.attachISCSI(t, got.Instance)
	require.NotNil(t, iscsi.Iqn)
	require.NotNil(t, iscsi.Port)
	assert.Equal(t, 3260, *iscsi.Port)

	_, err = c.compute.DetachVolume(ctx, core.DetachVolumeRequest{VolumeAttachmentId: iscsi.Id})
	require.NoError(t, err)

	freed, err := c.storage.GetVolume(ctx, core.GetVolumeRequest{VolumeId: iscsi.VolumeId})
	require.NoError(t, err)
	assert.Equal(t, core.VolumeLifecycleStateAvailable, freed.LifecycleState)

	_, err = c.compute.TerminateInstance(ctx, core.TerminateInstanceRequest{InstanceId: id})
	require.NoError(t, err)

	_, err = c.compute.GetInstance(ctx, core.GetInstanceRequest{InstanceId: id})

	svcErr, ok := common.IsServiceError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, 404, svcErr.GetHTTPStatusCode())
}

func TestBootVolumeSDKRoundTrip(t *testing.T) {
	c := newSDKClients(t)
	ctx := context.Background()
	compartment := common.String(config.DefaultTenancyOCID)

	launched := c.launch(t)

	listed, err := c.storage.ListBootVolumes(ctx, core.ListBootVolumesRequest{CompartmentId: launched.CompartmentId})
	require.NoError(t, err)
	require.NotEmpty(t, listed.Items)
	source := listed.Items[0]
	require.NotNil(t, source.SizeInMBs)
	assert.Equal(t, int64(50*1024), *source.SizeInMBs)

	created, err := c.storage.CreateBootVolume(ctx, core.CreateBootVolumeRequest{CreateBootVolumeDetails: core.CreateBootVolumeDetails{
		CompartmentId: compartment,
		DisplayName:   common.String("sdk-clone"),
		SizeInGBs:     common.Int64(60),
		SourceDetails: core.BootVolumeSourceFromBootVolumeDetails{Id: source.Id},
	}})
	require.NoError(t, err)
	require.NotNil(t, created.SizeInMBs)
	assert.Equal(t, int64(60*1024), *created.SizeInMBs)

	got, err := c.storage.GetBootVolume(ctx, core.GetBootVolumeRequest{BootVolumeId: created.Id})
	require.NoError(t, err)
	require.NotNil(t, got.SizeInMBs)
	assert.Equal(t, int64(60*1024), *got.SizeInMBs)

	updated, err := c.storage.UpdateBootVolume(ctx, core.UpdateBootVolumeRequest{
		BootVolumeId: created.Id,
		UpdateBootVolumeDetails: core.UpdateBootVolumeDetails{
			DisplayName: common.String("sdk-renamed"),
			SizeInGBs:   common.Int64(100),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, updated.SizeInMBs)
	assert.Equal(t, int64(100*1024), *updated.SizeInMBs)

	listed, err = c.storage.ListBootVolumes(ctx, core.ListBootVolumesRequest{CompartmentId: compartment})
	require.NoError(t, err)
	byID := map[string]core.BootVolume{}
	for _, bv := range listed.Items {
		byID[*bv.Id] = bv
	}
	require.Contains(t, byID, *source.Id)
	require.NotNil(t, byID[*source.Id].SizeInMBs)
	assert.Equal(t, int64(50*1024), *byID[*source.Id].SizeInMBs)
	require.Contains(t, byID, *created.Id)
	require.NotNil(t, byID[*created.Id].SizeInMBs)
	assert.Equal(t, int64(100*1024), *byID[*created.Id].SizeInMBs)
}
