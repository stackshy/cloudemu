package oci_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/oci"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestFactoryRecordsMarkedOperations: a marked method of every OCI service,
// called through the factory's API, leaves one work request in the compartment
// of its resource.
func TestFactoryRecordsMarkedOperations(t *testing.T) {
	const compartment = "ocid1.compartment.oc1..a"

	p := oci.New()
	ctx := scope.WithCompartment(t.Context(), compartment)

	vcn, err := p.VCN.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	require.NoError(t, err)
	require.NoError(t, p.VCN.AddVCNCIDR(ctx, vcn.ID, "10.1.0.0/16"))

	volume, err := p.Compute.CreateVolume(ctx, computedriver.VolumeConfig{Size: 50})
	require.NoError(t, err)

	group, err := p.Logging.CreateGroup(ctx, logdriver.OCILogGroupSpec{CompartmentID: compartment, DisplayName: "g"})
	require.NoError(t, err)

	table, err := p.NoSQL.CreateOCITable(ctx, dbdriver.OCITableSpec{
		Name: "t", CompartmentID: compartment, DDLStatement: "CREATE TABLE t (id STRING, PRIMARY KEY(id))",
		Limits: dbdriver.OCITableLimits{MaxReadUnits: 1, MaxWriteUnits: 1, MaxStorageInGBs: 1, CapacityMode: "PROVISIONED"},
	})
	require.NoError(t, err)

	v, err := p.Vault.CreateVault(ctx, &secretsdriver.OCIVaultSpec{CompartmentID: compartment, DisplayName: "v"})
	require.NoError(t, err)

	topic, err := p.Notifications.CreateTopic(ctx, notifdriver.TopicConfig{
		Name: "t", Scope: scope.Scope{Compartment: compartment},
	})
	require.NoError(t, err)

	_, err = p.Notifications.DeleteTopicIfMatch(ctx, topic.ID, "")
	require.NoError(t, err)

	for service, want := range map[string]struct{ typ, target string }{
		"vcn":           {"ADD_VCN_CIDR", vcn.ID},
		"compute":       {"CREATE_VOLUME", volume.ID},
		"logging":       {"CREATE_LOG_GROUP", group.ID},
		"nosql":         {"CREATE_TABLE", table.ID},
		"vault":         {"CREATE_VAULT", v.ID},
		"notifications": {"DELETE_TOPIC", topic.ID},
	} {
		assertOneWorkRequest(t, p, service, compartment, want.typ, want.target)
	}

	child, err := p.Identity.CreateCompartment(ctx, iamdriver.OCICompartmentSpec{
		ParentID: config.DefaultTenancyOCID, Name: "c", Description: "d",
	})
	require.NoError(t, err)
	assertOneWorkRequest(t, p, "identity", config.DefaultTenancyOCID, "CREATE_COMPARTMENT", child.ID)

	require.NoError(t, p.ObjectStorage.CreateBucket(ctx, "b"))
	require.NoError(t, p.ObjectStorage.PutObject(ctx, "b", "a", []byte("v"), "", nil))
	require.NoError(t, p.ObjectStorage.CopyObjectWith(ctx, storagedriver.OCICopySpec{
		SourceBucket: "b", SourceObject: "a", DestinationBucket: "b", DestinationObject: "k",
		DestinationRegion: p.ObjectStorage.Region(),
	}))
	assertOneWorkRequest(t, p, "objectstorage", p.ObjectStorage.Scope("b").Compartment, "COPY_OBJECT", "b/k")
}

func assertOneWorkRequest(t *testing.T, p *oci.Provider, service, compartment, typ, target string) {
	t.Helper()

	ops, err := p.Operations.ListOperations(t.Context(), compartment, opdriver.Filter{Service: service})
	require.NoError(t, err)
	require.Len(t, ops, 1, service)
	assert.Equal(t, opdriver.KindWorkRequest, ops[0].Kind, service)
	assert.Equal(t, typ, ops[0].Type, service)
	assert.Equal(t, target, ops[0].Target, service)
	assert.True(t, ops[0].Done, service)
}

// TestFailedCallLeavesNoWorkRequest: OCI answers a rejected call with an error
// and no work request.
func TestFailedCallLeavesNoWorkRequest(t *testing.T) {
	p := oci.New()

	require.Error(t, p.VCN.AddVCNCIDR(t.Context(), "ocid1.vcn.oc1.iad.missing", "10.1.0.0/16"))

	ops, err := p.Operations.ListOperations(t.Context(), config.DefaultTenancyOCID, opdriver.Filter{})
	require.NoError(t, err)
	assert.Empty(t, ops)
}
