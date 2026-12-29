package aws_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	cfgdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	ksdriver "github.com/stackshy/cloudemu/v2/services/keyspaces/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

func check(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func startConfig(t *testing.T, p *aws.Provider, bucket string) {
	t.Helper()

	ctx := context.Background()
	check(t, p.Config.PutConfigurationRecorder(ctx, cfgdriver.ConfigurationRecorder{
		Name: "default", RoleARN: "arn:aws:iam::123456789012:role/config",
		RecordingGroup: &cfgdriver.RecordingGroup{AllSupported: true, IncludeGlobalResourceTypes: true},
	}))
	check(t, p.Config.PutDeliveryChannel(ctx, cfgdriver.DeliveryChannel{Name: "default", S3BucketName: bucket}))
	check(t, p.Config.StartConfigurationRecorder(ctx, "default"))
}

func recorded(t *testing.T, p *aws.Provider, typ string) []cfgdriver.ResourceKey {
	t.Helper()

	keys, _, err := p.Config.ListDiscoveredResources(context.Background(), typ, nil, cfgdriver.Page{})
	check(t, err)

	return keys
}

// TestConfigRecordsOtherServices creates resources in several services and
// checks that Config records them under the ids and names it uses.
func TestConfigRecordsOtherServices(t *testing.T) {
	ctx := context.Background()
	p := aws.New(config.WithRegion("us-east-1"))

	check(t, p.S3.CreateBucket(ctx, "data"))

	db, err := p.RDS.CreateInstance(ctx, rdsdriver.InstanceConfig{
		ID: "db1", Engine: "mysql", InstanceClass: "db.t3.micro", AllocatedStorage: 20, StorageEncrypted: true,
		MasterUsername: "admin", MasterUserPassword: "password1",
	})
	check(t, err)

	q, err := p.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "jobs"})
	check(t, err)

	user, err := p.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "ann"})
	check(t, err)

	check(t, p.DynamoDB.CreateTable(ctx, dbdriver.TableConfig{Name: "orders", PartitionKey: "id"}))

	ec2, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "ami-1", InstanceType: "t3.micro"}, 1)
	check(t, err)

	startConfig(t, p, "data")

	for _, want := range []cfgdriver.ResourceKey{
		{ResourceType: "AWS::S3::Bucket", ResourceID: "data", ResourceName: "data"},
		{ResourceType: "AWS::RDS::DBInstance", ResourceID: db.DbiResourceID, ResourceName: "db1"},
		{ResourceType: "AWS::SQS::Queue", ResourceID: q.URL, ResourceName: "jobs"},
		{ResourceType: "AWS::IAM::User", ResourceID: user.ID, ResourceName: "ann"},
		{ResourceType: "AWS::DynamoDB::Table", ResourceID: "orders", ResourceName: "orders"},
		{ResourceType: "AWS::EC2::Instance", ResourceID: ec2[0].ID},
	} {
		if got := recorded(t, p, want.ResourceType); len(got) != 1 || got[0] != want {
			t.Errorf("recorded %v, want %v", got, want)
		}
	}

	items, _, err := p.Config.GetResourceConfigHistory(ctx, "AWS::RDS::DBInstance", db.DbiResourceID, cfgdriver.Page{})
	check(t, err)

	var cfg struct{ StorageEncrypted bool }
	check(t, json.Unmarshal([]byte(items[0].Configuration), &cfg))

	if !cfg.StorageEncrypted || items[0].Arn != db.ARN {
		t.Errorf("configuration of the database: %s", items[0].Configuration)
	}

	// Reading an idle account again records nothing: configurations are stable.
	for range 3 {
		if p.Config.Tick(ctx, time.Now()) {
			t.Fatal("an idle account produced a change")
		}
	}

	check(t, p.EC2.TerminateInstances(ctx, []string{ec2[0].ID}))

	if got := recorded(t, p, "AWS::EC2::Instance"); len(got) != 0 {
		t.Errorf("a terminated instance is still recorded: %v", got)
	}
}

// TestConfigIsRegional checks that a region's recorder sees its own resources.
func TestConfigIsRegional(t *testing.T) {
	ctx := context.Background()
	east := aws.New(config.WithRegion("us-east-1"))
	west := aws.NewRegional(east.Globals(), config.WithRegion("us-west-2"))

	_, err := east.SQS.CreateQueue(ctx, mqdriver.QueueConfig{Name: "east"})
	check(t, err)
	check(t, east.S3.CreateBucket(ctx, "east-bucket"))

	// The delivery bucket may live in another region.
	startConfig(t, west, "east-bucket")

	if got := recorded(t, west, "AWS::SQS::Queue"); len(got) != 0 {
		t.Errorf("queues of another region: %v", got)
	}

	if got := recorded(t, west, "AWS::S3::Bucket"); len(got) != 0 {
		t.Errorf("buckets of another region: %v", got)
	}
}

// TestConfigSkipsSystemKeyspaces checks that the keyspaces AWS creates in every
// account are not recorded as the account's own.
func TestConfigSkipsSystemKeyspaces(t *testing.T) {
	ctx := context.Background()
	p := aws.New(config.WithRegion("us-east-1"))

	check(t, p.S3.CreateBucket(ctx, "data"))
	startConfig(t, p, "data")

	if got := recorded(t, p, "AWS::Cassandra::Keyspace"); len(got) != 0 {
		t.Errorf("an empty account has keyspaces: %v", got)
	}

	_, err := p.Keyspaces.CreateKeyspace(ctx, ksdriver.CreateKeyspaceConfig{Name: "orders"})
	check(t, err)

	if got := recorded(t, p, "AWS::Cassandra::Keyspace"); len(got) != 1 || got[0].ResourceID != "orders" {
		t.Errorf("keyspaces: %v", got)
	}
}
