package resourcediscovery_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/dynamodb"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	"github.com/stackshy/cloudemu/v2/providers/aws/lambda"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/providers/aws/secretsmanager"
	"github.com/stackshy/cloudemu/v2/providers/aws/sns"
	"github.com/stackshy/cloudemu/v2/providers/aws/sqs"
	"github.com/stackshy/cloudemu/v2/providers/aws/vpc"
	azurevm "github.com/stackshy/cloudemu/v2/providers/azure/virtualmachines"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	engine  *resourcediscovery.Engine
	ec2     *ec2.Mock
	vpc     *vpc.Mock
	s3      *s3.Mock
	ddb     *dynamodb.Mock
	lambda  *lambda.Mock
	secrets *secretsmanager.Mock
	sns     *sns.Mock
	sqs     *sqs.Mock
}

func newAWSFixture(t *testing.T) *fixture {
	t.Helper()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))

	ec2Mock := ec2.New(opts)
	vpcMock := vpc.New(opts)
	s3Mock := s3.New(opts)
	ddbMock := dynamodb.New(opts)
	lambdaMock := lambda.New(opts)
	secretsMock := secretsmanager.New(opts)
	snsMock := sns.New(opts)
	sqsMock := sqs.New(opts)

	eng := resourcediscovery.New(resourcediscovery.ProviderAWS, "123456789012", "us-east-1", &resourcediscovery.Drivers{
		Compute:      ec2Mock,
		Networking:   vpcMock,
		Storage:      s3Mock,
		Database:     ddbMock,
		Serverless:   lambdaMock,
		Secrets:      secretsMock,
		Notification: snsMock,
		MessageQueue: sqsMock,
	})

	return &fixture{
		engine:  eng,
		ec2:     ec2Mock,
		vpc:     vpcMock,
		s3:      s3Mock,
		ddb:     ddbMock,
		lambda:  lambdaMock,
		secrets: secretsMock,
		sns:     snsMock,
		sqs:     sqsMock,
	}
}

// TestListAllEmpty confirms an account with no user-created resources lists
// only the account/region's seeded default VPC family (a VPC, its 3 default
// subnets, default security group, main route table, and internet gateway),
// since real EC2 never has a truly empty networking surface, and nothing from any
// other service.
func TestListAllEmpty(t *testing.T) {
	f := newAWSFixture(t)

	out, err := f.engine.ListAll(context.Background())
	require.NoError(t, err)

	byType := groupByType(out)
	assert.Len(t, byType[resourcediscovery.TypeVPC], 1, "seeded default vpc")
	assert.Len(t, byType[resourcediscovery.TypeSubnet], 3, "seeded default subnets")
	assert.Len(t, byType[resourcediscovery.TypeSecurityGroup], 1, "seeded default security group")
	assert.Len(t, byType[resourcediscovery.TypeRouteTable], 1, "seeded main route table")
	assert.Len(t, byType[resourcediscovery.TypeInternetGateway], 1, "seeded default internet gateway")
	assert.Len(t, out, 7, "no resources beyond the seeded default VPC family")
}

func TestListAllAcrossServices(t *testing.T) {
	ctx := context.Background()
	f := newAWSFixture(t)

	seedCompute(t, f, map[string]string{"env": "prod"})
	seedVPC(t, f, map[string]string{"env": "prod"})
	seedS3(t, f, "data-bucket", map[string]string{"env": "stage"})
	seedDDB(t, f, "users", map[string]string{"env": "prod", "team": "core"})
	seedLambda(t, f, "handler", map[string]string{"env": "stage"})

	out, err := f.engine.ListAll(ctx)
	require.NoError(t, err)

	byType := groupByType(out)
	assert.Len(t, byType[resourcediscovery.TypeInstance], 1, "compute instance")
	// 1 seeded account/region default VPC + the 1 created by seedVPC.
	assert.Len(t, byType[resourcediscovery.TypeVPC], 2, "vpc")
	assert.Len(t, byType[resourcediscovery.TypeBucket], 1, "bucket")
	assert.Len(t, byType[resourcediscovery.TypeTable], 1, "table")
	assert.Len(t, byType[resourcediscovery.TypeFunction], 1, "function")
}

func TestListWithQueryFilters(t *testing.T) {
	ctx := context.Background()
	f := newAWSFixture(t)

	seedCompute(t, f, map[string]string{"env": "prod"})
	seedDDB(t, f, "users", map[string]string{"env": "prod"})
	seedDDB(t, f, "stage-cache", map[string]string{"env": "stage"})

	t.Run("by service", func(t *testing.T) {
		got, err := f.engine.List(ctx, resourcediscovery.Query{Services: []string{resourcediscovery.ServiceDatabase}})
		require.NoError(t, err)
		assert.Len(t, got, 2)
		for _, r := range got {
			assert.Equal(t, resourcediscovery.ServiceDatabase, r.Service)
		}
	})

	t.Run("by type", func(t *testing.T) {
		got, err := f.engine.List(ctx, resourcediscovery.Query{Type: resourcediscovery.TypeInstance})
		require.NoError(t, err)
		assert.Len(t, got, 1)
		assert.Equal(t, resourcediscovery.TypeInstance, got[0].Type)
	})

	t.Run("by tag key+value", func(t *testing.T) {
		got, err := f.engine.List(ctx, resourcediscovery.Query{Tags: map[string]string{"env": "prod"}})
		require.NoError(t, err)
		assert.Len(t, got, 2, "expected compute + users table")
	})

	t.Run("by tag key only", func(t *testing.T) {
		got, err := f.engine.List(ctx, resourcediscovery.Query{Tags: map[string]string{"env": ""}})
		require.NoError(t, err)
		assert.Len(t, got, 3, "all 3 carry env tag")
	})
}

func TestSearchByTag(t *testing.T) {
	ctx := context.Background()
	f := newAWSFixture(t)

	seedDDB(t, f, "prod-tbl", map[string]string{"env": "prod"})
	seedDDB(t, f, "stage-tbl", map[string]string{"env": "stage"})

	got, err := f.engine.SearchByTag(ctx, "env", "prod")
	require.NoError(t, err)
	assert.Len(t, got, 1)
	assert.Equal(t, "prod-tbl", got[0].ID)
}

func TestGetTagKeysAndValues(t *testing.T) {
	ctx := context.Background()
	f := newAWSFixture(t)

	seedCompute(t, f, map[string]string{"env": "prod", "team": "core"})
	seedDDB(t, f, "tbl", map[string]string{"env": "stage"})

	keys, err := f.engine.GetTagKeys(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"env", "team"}, keys)

	envValues, err := f.engine.GetTagValues(ctx, "env")
	require.NoError(t, err)
	assert.Equal(t, []string{"prod", "stage"}, envValues)

	missing, err := f.engine.GetTagValues(ctx, "missing")
	require.NoError(t, err)
	assert.Empty(t, missing)
}

func TestARNShapes(t *testing.T) {
	ctx := context.Background()
	f := newAWSFixture(t)

	seedCompute(t, f, nil)
	seedVPC(t, f, nil)
	seedS3(t, f, "my-bkt", nil)
	seedDDB(t, f, "my-tbl", nil)
	seedLambda(t, f, "my-fn", nil)

	out, err := f.engine.ListAll(ctx)
	require.NoError(t, err)

	for _, r := range out {
		switch r.Type {
		case resourcediscovery.TypeInstance:
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:instance/"),
				"unexpected instance ARN: %s", r.ARN)
		case resourcediscovery.TypeVolume:
			// Each launched instance materializes a root EBS volume.
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:volume/"),
				"unexpected volume ARN: %s", r.ARN)
		case resourcediscovery.TypeVPC:
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:vpc/"),
				"unexpected VPC ARN: %s", r.ARN)
		case resourcediscovery.TypeSubnet:
			// The account/region's seeded default VPC surfaces its default subnets.
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:subnet/"),
				"unexpected subnet ARN: %s", r.ARN)
		case resourcediscovery.TypeBucket:
			assert.Equal(t, "arn:aws:s3:::my-bkt", r.ARN)
		case resourcediscovery.TypeTable:
			assert.Equal(t, "arn:aws:dynamodb:us-east-1:123456789012:table/my-tbl", r.ARN)
		case resourcediscovery.TypeFunction:
			// Lambda mock builds its own ARN; we just require non-empty.
			assert.NotEmpty(t, r.ARN)
		case resourcediscovery.TypeSecurityGroup:
			// Every VPC surfaces its auto-created default security group.
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:security-group/"),
				"unexpected security group ARN: %s", r.ARN)
		case resourcediscovery.TypeRouteTable:
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:route-table/"),
				"unexpected route table ARN: %s", r.ARN)
		case resourcediscovery.TypeNATGateway:
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:natgateway/"),
				"unexpected nat gateway ARN: %s", r.ARN)
		case resourcediscovery.TypeInternetGateway:
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:internet-gateway/"),
				"unexpected internet gateway ARN: %s", r.ARN)
		case resourcediscovery.TypePeeringConnection:
			assert.True(t, strings.HasPrefix(r.ARN, "arn:aws:ec2:us-east-1:123456789012:vpc-peering-connection/"),
				"unexpected peering connection ARN: %s", r.ARN)
		default:
			t.Fatalf("unexpected resource type: %s", r.Type)
		}
	}
}

func TestNilDriversSkipped(t *testing.T) {
	ctx := context.Background()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))
	ddbMock := dynamodb.New(opts)

	eng := resourcediscovery.New(resourcediscovery.ProviderAWS, "acct", "us-east-1", &resourcediscovery.Drivers{Database: ddbMock})
	require.NoError(t, ddbMock.CreateTable(ctx, dbdriver.TableConfig{Name: "only", PartitionKey: "pk"}))

	out, err := eng.ListAll(ctx)
	require.NoError(t, err)
	assert.Len(t, out, 1)
	assert.Equal(t, resourcediscovery.ServiceDatabase, out[0].Service)
}

// TestWalkComputeDiscoversHiddenManagedInstance proves resource discovery is an
// internal caller: even when the account hides managed resources from the
// public Describe API, a managed (service-owned) instance must still be
// discovered by the walker.
func TestWalkComputeDiscoversHiddenManagedInstance(t *testing.T) {
	ctx := context.Background()
	f := newAWSFixture(t)

	managed, err := f.ec2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-managed", InstanceType: "t2.micro", Managed: true, Principal: "eks.amazonaws.com",
	}, 1)
	require.NoError(t, err)
	require.NoError(t, f.ec2.SetManagedResourceVisibility("hidden"))

	// Sanity: the public list (no opt-in) hides it.
	public, err := f.ec2.DescribeInstances(ctx, nil, nil)
	require.NoError(t, err)
	assert.NotContains(t, computeIDs(public), managed[0].ID, "public describe must hide the managed instance")

	// Discovery must still surface it.
	out, err := f.engine.ListAll(ctx)
	require.NoError(t, err)

	var found bool

	for i := range out {
		if out[i].Type == resourcediscovery.TypeInstance && out[i].ID == managed[0].ID {
			found = true
		}
	}

	assert.True(t, found, "resource discovery must surface the hidden managed instance")
}

func computeIDs(insts []computedriver.Instance) []string {
	ids := make([]string, len(insts))
	for i := range insts {
		ids[i] = insts[i].ID
	}

	return ids
}

func seedCompute(t *testing.T, f *fixture, tags map[string]string) {
	t.Helper()
	_, err := f.ec2.RunInstances(context.Background(), computedriver.InstanceConfig{
		ImageID: "ami-1", InstanceType: "t2.micro", Tags: tags,
	}, 1)
	require.NoError(t, err)
}

func seedVPC(t *testing.T, f *fixture, tags map[string]string) {
	t.Helper()
	_, err := f.vpc.CreateVPC(context.Background(), netdriver.VPCConfig{
		CIDRBlock: "10.0.0.0/16", Tags: tags,
	})
	require.NoError(t, err)
}

func seedS3(t *testing.T, f *fixture, name string, tags map[string]string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.s3.CreateBucket(ctx, name))
	if len(tags) > 0 {
		require.NoError(t, f.s3.PutBucketTagging(ctx, name, tags))
	}
}

func seedDDB(t *testing.T, f *fixture, name string, tags map[string]string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.ddb.CreateTable(ctx, dbdriver.TableConfig{Name: name, PartitionKey: "pk"}))
	if len(tags) > 0 {
		require.NoError(t, f.ddb.TagResource(ctx, name, tags))
	}
}

func seedLambda(t *testing.T, f *fixture, name string, tags map[string]string) {
	t.Helper()
	_, err := f.lambda.CreateFunction(context.Background(), serverlessdriver.FunctionConfig{
		Name: name, Runtime: "go1.x", Handler: "main", Memory: 128, Timeout: 30, Tags: tags,
	})
	require.NoError(t, err)
}

func seedSecret(t *testing.T, f *fixture, name string, tags map[string]string) {
	t.Helper()
	_, err := f.secrets.CreateSecret(context.Background(),
		secretsdriver.SecretConfig{Name: name, Tags: tags}, []byte("value"))
	require.NoError(t, err)
}

func seedSNS(t *testing.T, f *fixture, name string, tags map[string]string) {
	t.Helper()
	_, err := f.sns.CreateTopic(context.Background(), notifdriver.TopicConfig{Name: name, Tags: tags})
	require.NoError(t, err)
}

func seedSQS(t *testing.T, f *fixture, name string, tags map[string]string) {
	t.Helper()
	_, err := f.sqs.CreateQueue(context.Background(), mqdriver.QueueConfig{Name: name, Tags: tags})
	require.NoError(t, err)
}

func groupByType(rs []resourcediscovery.Resource) map[string][]resourcediscovery.Resource {
	out := make(map[string][]resourcediscovery.Resource)
	for _, r := range rs {
		out[r.Type] = append(out[r.Type], r)
	}
	return out
}

// failingDatabase wraps a real Database driver and forces ListTables (or
// ListTagsOfResource, if set) to return the supplied error. All other
// methods delegate to the embedded interface.
type failingDatabase struct {
	dbdriver.Database
	listErr    error
	listTagErr error
}

func (f *failingDatabase) ListTables(ctx context.Context) ([]string, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.Database.ListTables(ctx)
}

func (f *failingDatabase) ListTagsOfResource(ctx context.Context, table string) (map[string]string, error) {
	if f.listTagErr != nil {
		return nil, f.listTagErr
	}
	return f.Database.ListTagsOfResource(ctx, table)
}

// failingStorage wraps a real Storage driver and forces GetBucketTagging
// to return the supplied error.
type failingStorage struct {
	storagedriver.Bucket
	tagErr error
}

func (f *failingStorage) GetBucketTagging(ctx context.Context, bucket string) (map[string]string, error) {
	if f.tagErr != nil {
		return nil, f.tagErr
	}
	return f.Bucket.GetBucketTagging(ctx, bucket)
}

func TestWalkerErrorPropagation(t *testing.T) {
	ctx := context.Background()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))

	t.Run("ListTables error wraps with walker name", func(t *testing.T) {
		sentinel := errors.New("listtables blew up")
		db := &failingDatabase{Database: dynamodb.New(opts), listErr: sentinel}

		eng := resourcediscovery.New(resourcediscovery.ProviderAWS, "acct", "us-east-1", &resourcediscovery.Drivers{Database: db})
		_, err := eng.ListAll(ctx)
		require.Error(t, err)
		assert.ErrorIs(t, err, sentinel, "sentinel should propagate via %%w")
		assert.Contains(t, err.Error(), "walkDatabase", "error should be wrapped with walker name")
	})

	t.Run("non-NotFound tag-lookup error propagates", func(t *testing.T) {
		sentinel := errors.New("tagging service unavailable")

		realDB := dynamodb.New(opts)
		require.NoError(t, realDB.CreateTable(ctx, dbdriver.TableConfig{Name: "t1", PartitionKey: "pk"}))

		db := &failingDatabase{Database: realDB, listTagErr: sentinel}
		eng := resourcediscovery.New(resourcediscovery.ProviderAWS, "acct", "us-east-1", &resourcediscovery.Drivers{Database: db})

		_, err := eng.ListAll(ctx)
		require.Error(t, err)
		assert.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), `"t1"`, "error should name the resource that failed")
	})

	t.Run("NotFound tag-lookup is treated as race and resource is skipped", func(t *testing.T) {
		realDB := dynamodb.New(opts)
		require.NoError(t, realDB.CreateTable(ctx, dbdriver.TableConfig{Name: "alive", PartitionKey: "pk"}))

		// Force every ListTagsOfResource to look like the table was deleted
		// mid-walk. The walker should drop the resource silently rather
		// than failing the whole ListAll.
		db := &failingDatabase{
			Database:   realDB,
			listTagErr: cerrors.Newf(cerrors.NotFound, "table gone"),
		}
		eng := resourcediscovery.New(resourcediscovery.ProviderAWS, "acct", "us-east-1", &resourcediscovery.Drivers{Database: db})

		out, err := eng.ListAll(ctx)
		require.NoError(t, err)
		assert.Empty(t, out, "race-disappeared resources should be skipped, not surfaced")
	})

	t.Run("storage tag-lookup error propagates", func(t *testing.T) {
		sentinel := errors.New("s3 tagging timeout")

		realS3 := s3.New(opts)
		require.NoError(t, realS3.CreateBucket(ctx, "bkt"))

		bkt := &failingStorage{Bucket: realS3, tagErr: sentinel}
		eng := resourcediscovery.New(resourcediscovery.ProviderAWS, "acct", "us-east-1", &resourcediscovery.Drivers{Storage: bkt})

		_, err := eng.ListAll(ctx)
		require.Error(t, err)
		assert.ErrorIs(t, err, sentinel)
		assert.Contains(t, err.Error(), `"bkt"`)
	})
}

// TestVolumeManagedByUsesInstanceResourceGroup verifies an attached volume's
// managedBy back-reference is built with the owning VM's real resource group,
// so it matches the RG-aware id the VM itself carries (an ARM-created Azure VM
// records its resource group; the disk must point at the same id, not a
// "default" one that would not exist in the inventory).
func TestVolumeManagedByUsesInstanceResourceGroup(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	vm := azurevm.New(config.NewOptions(config.WithClock(fc), config.WithAccountID("sub-1")))

	insts, err := vm.RunInstances(ctx, computedriver.InstanceConfig{
		InstanceType: "Standard_D2s_v3", ResourceGroup: "rg-app", Region: "westeurope",
	}, 1)
	require.NoError(t, err)
	require.Len(t, insts, 1)

	vol, err := vm.CreateVolume(ctx, computedriver.VolumeConfig{Size: 32})
	require.NoError(t, err)
	require.NoError(t, vm.AttachVolume(ctx, vol.ID, insts[0].ID, "/dev/sdb"))

	engine := resourcediscovery.New(resourcediscovery.ProviderAzure, "sub-1", "westeurope", &resourcediscovery.Drivers{Compute: vm})

	out, err := engine.ListAll(ctx)
	require.NoError(t, err)

	var vmARN, volManagedBy string
	for i := range out {
		switch out[i].Type {
		case resourcediscovery.TypeInstance:
			vmARN = out[i].ARN
		case resourcediscovery.TypeVolume:
			volManagedBy = out[i].ManagedBy
		}
	}

	require.NotEmpty(t, vmARN)
	require.NotEmpty(t, volManagedBy)
	assert.Contains(t, vmARN, "/resourceGroups/rg-app/")
	assert.Equal(t, vmARN, volManagedBy, "volume managedBy must match the owning VM's id")
}
