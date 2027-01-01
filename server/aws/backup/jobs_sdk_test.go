package backup_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	backupapi "github.com/aws/aws-sdk-go-v2/service/backup"
	backuptypes "github.com/aws/aws-sdk-go-v2/service/backup/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/efs"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

const testRole = "arn:aws:iam::123456789012:role/backup"

var testTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func fixedClock() config.Option { return config.WithClock(config.NewFakeClock(testTime)) }

// stack is one Region's server with the SDK clients the job tests use.
type stack struct {
	url    string
	cfg    aws.Config
	backup *backupapi.Client
	ddb    *dynamodb.Client
	ec2    *ec2.Client
	rds    *rds.Client
	efs    *efs.Client
}

func serve(t *testing.T, p *awsprovider.Provider) *stack {
	t.Helper()

	ts := httptest.NewServer(awsserver.NewFromProvider(p))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, p.Region, "test", "test", "")

	return &stack{
		url: ts.URL, cfg: cfg, backup: backupapi.NewFromConfig(cfg), ddb: dynamodb.NewFromConfig(cfg),
		ec2: ec2.NewFromConfig(cfg), rds: rds.NewFromConfig(cfg), efs: efs.NewFromConfig(cfg),
	}
}

func must[T any](t *testing.T) func(T, error) T {
	t.Helper()

	return func(v T, err error) T {
		t.Helper()

		if err != nil {
			t.Fatal(err)
		}

		return v
	}
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()

	var api smithy.APIError
	if !errors.As(err, &api) || api.ErrorCode() != code {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

func (s *stack) vault(t *testing.T, name string) string {
	t.Helper()

	return aws.ToString(mustCreateVault(t, s.backup, name).BackupVaultArn)
}

func (s *stack) backUp(t *testing.T, vault, resourceArn string) *backupapi.DescribeBackupJobOutput {
	t.Helper()

	started := must[*backupapi.StartBackupJobOutput](t)(s.backup.StartBackupJob(context.Background(), &backupapi.StartBackupJobInput{
		BackupVaultName: &vault, ResourceArn: &resourceArn, IamRoleArn: aws.String(testRole),
	}))

	return must[*backupapi.DescribeBackupJobOutput](t)(s.backup.DescribeBackupJob(context.Background(),
		&backupapi.DescribeBackupJobInput{BackupJobId: started.BackupJobId}))
}

// volumes describes the volumes of an instance by device.
func (s *stack) volumes(t *testing.T, instance string) map[string]string {
	t.Helper()

	out := map[string]string{}
	got := must[*ec2.DescribeVolumesOutput](t)(s.ec2.DescribeVolumes(context.Background(), &ec2.DescribeVolumesInput{}))

	for i := range got.Volumes {
		v := &got.Volumes[i]
		for _, a := range v.Attachments {
			if aws.ToString(a.InstanceId) == instance {
				out[aws.ToString(a.Device)] = fmt.Sprintf("%d GiB %s, deleted with the instance: %t",
					aws.ToInt32(v.Size), v.VolumeType, aws.ToBool(a.DeleteOnTermination))
			}
		}
	}

	return out
}

func (s *stack) restore(t *testing.T, point *string, metadata map[string]string) *backupapi.DescribeRestoreJobOutput {
	t.Helper()

	started := must[*backupapi.StartRestoreJobOutput](t)(s.backup.StartRestoreJob(context.Background(), &backupapi.StartRestoreJobInput{
		RecoveryPointArn: point, IamRoleArn: aws.String(testRole), Metadata: metadata, CopySourceTagsToRestoredResource: true,
	}))

	return must[*backupapi.DescribeRestoreJobOutput](t)(s.backup.DescribeRestoreJob(context.Background(),
		&backupapi.DescribeRestoreJobInput{RestoreJobId: started.RestoreJobId}))
}

func (s *stack) table(t *testing.T, name string) string {
	t.Helper()

	out := must[*dynamodb.CreateTableOutput](t)(s.ddb.CreateTable(context.Background(), &dynamodb.CreateTableInput{
		TableName: &name, BillingMode: ddbtypes.BillingModePayPerRequest,
		AttributeDefinitions: []ddbtypes.AttributeDefinition{{AttributeName: aws.String("id"), AttributeType: ddbtypes.ScalarAttributeTypeS}},
		KeySchema:            []ddbtypes.KeySchemaElement{{AttributeName: aws.String("id"), KeyType: ddbtypes.KeyTypeHash}},
		Tags:                 []ddbtypes.Tag{{Key: aws.String("team"), Value: aws.String("a")}},
	}))

	must[*dynamodb.PutItemOutput](t)(s.ddb.PutItem(context.Background(), &dynamodb.PutItemInput{
		TableName: &name, Item: map[string]ddbtypes.AttributeValue{"id": &ddbtypes.AttributeValueMemberS{Value: "1"}},
	}))

	return aws.ToString(out.TableDescription.TableArn)
}

func (s *stack) items(t *testing.T, table string) int32 {
	t.Helper()

	return must[*dynamodb.ScanOutput](t)(s.ddb.Scan(context.Background(), &dynamodb.ScanInput{TableName: &table})).Count
}

func requireBackedUp(t *testing.T, j *backupapi.DescribeBackupJobOutput, wantType string) {
	t.Helper()

	if j.State != backuptypes.BackupJobStateCompleted || aws.ToString(j.ResourceType) != wantType {
		t.Fatalf("backup job = %s %s (%s), want COMPLETED %s",
			j.State, aws.ToString(j.ResourceType), aws.ToString(j.StatusMessage), wantType)
	}
}

func requireRestored(t *testing.T, j *backupapi.DescribeRestoreJobOutput) string {
	t.Helper()

	if j.Status != backuptypes.RestoreJobStatusCompleted {
		t.Fatalf("restore job = %s (%s), want COMPLETED", j.Status, aws.ToString(j.StatusMessage))
	}

	return aws.ToString(j.CreatedResourceArn)
}

func TestDynamoDBBackupAndRestore(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")
	table := s.table(t, "orders")

	j := s.backUp(t, "vault", table)
	requireBackedUp(t, j, "DynamoDB")

	if !strings.HasPrefix(aws.ToString(j.RecoveryPointArn), "arn:aws:backup:us-east-1:123456789012:recovery-point:") {
		t.Fatalf("recovery point ARN = %s", aws.ToString(j.RecoveryPointArn))
	}

	v := must[*backupapi.DescribeBackupVaultOutput](t)(s.backup.DescribeBackupVault(ctx, &backupapi.DescribeBackupVaultInput{BackupVaultName: aws.String("vault")}))
	if v.NumberOfRecoveryPoints != 1 {
		t.Fatalf("NumberOfRecoveryPoints = %d, want 1", v.NumberOfRecoveryPoints)
	}

	// A backup AWS Backup took is not one of the user's own.
	if own := must[*dynamodb.ListBackupsOutput](t)(s.ddb.ListBackups(ctx, &dynamodb.ListBackupsInput{})); len(own.BackupSummaries) != 0 {
		t.Fatalf("ListBackups shows %d backups by default", len(own.BackupSummaries))
	}

	managed := &dynamodb.ListBackupsInput{BackupType: ddbtypes.BackupTypeFilterAwsBackup}
	if got := must[*dynamodb.ListBackupsOutput](t)(s.ddb.ListBackups(ctx, managed)); len(got.BackupSummaries) != 1 {
		t.Fatalf("ListBackups shows %d AWS_BACKUP backups, want 1", len(got.BackupSummaries))
	}

	must[*dynamodb.DeleteTableOutput](t)(s.ddb.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String("orders")}))

	created := requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{"targetTableName": "orders2"}))
	if !strings.HasSuffix(created, ":table/orders2") || s.items(t, "orders2") != 1 {
		t.Fatalf("restored %s with %d items", created, s.items(t, "orders2"))
	}

	tags := must[*dynamodb.ListTagsOfResourceOutput](t)(s.ddb.ListTagsOfResource(ctx, &dynamodb.ListTagsOfResourceInput{ResourceArn: &created}))
	if len(tags.Tags) != 1 {
		t.Fatalf("restored table has tags %v, want the source's", tags.Tags)
	}

	if again := s.restore(t, j.RecoveryPointArn, map[string]string{"targetTableName": "orders2"}); again.Status != backuptypes.RestoreJobStatusFailed {
		t.Fatalf("restoring onto an existing table: %s, want FAILED", again.Status)
	}

	_, err := s.backup.StartRestoreJob(ctx, &backupapi.StartRestoreJobInput{RecoveryPointArn: j.RecoveryPointArn, Metadata: map[string]string{}})
	wantCode(t, err, "InvalidParameterValueException")
}

func TestEBSBackupAndRestore(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	vol := must[*ec2.CreateVolumeOutput](t)(s.ec2.CreateVolume(ctx, &ec2.CreateVolumeInput{
		AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(8), VolumeType: ec2types.VolumeTypeGp3,
	}))
	arn := "arn:aws:ec2:us-east-1:123456789012:volume/" + aws.ToString(vol.VolumeId)

	j := s.backUp(t, "vault", arn)
	requireBackedUp(t, j, "EBS")

	const gib = 1 << 30
	if aws.ToInt64(j.BackupSizeInBytes) != 8*gib {
		t.Fatalf("size = %d, want the provisioned size", aws.ToInt64(j.BackupSizeInBytes))
	}

	// The recovery point is the EBS snapshot, and its ARN holds a slash.
	_, id, found := strings.Cut(aws.ToString(j.RecoveryPointArn), "::snapshot/")
	if !found {
		t.Fatalf("recovery point ARN = %s", aws.ToString(j.RecoveryPointArn))
	}

	must[*ec2.DescribeSnapshotsOutput](t)(s.ec2.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: []string{id}}))

	in := backupapi.DescribeRecoveryPointInput{BackupVaultName: aws.String("vault"), RecoveryPointArn: j.RecoveryPointArn}
	p := must[*backupapi.DescribeRecoveryPointOutput](t)(s.backup.DescribeRecoveryPoint(ctx, &in))

	if p.Status != backuptypes.RecoveryPointStatusCompleted || aws.ToString(p.ResourceArn) != arn {
		t.Fatalf("recovery point = %s of %s", p.Status, aws.ToString(p.ResourceArn))
	}

	if _, err := s.backup.TagResource(ctx, &backupapi.TagResourceInput{ResourceArn: j.RecoveryPointArn, Tags: map[string]string{"x": "1"}}); err != nil {
		t.Fatal(err)
	}

	if got := must[*backupapi.ListTagsOutput](t)(s.backup.ListTags(ctx, &backupapi.ListTagsInput{ResourceArn: j.RecoveryPointArn})); got.Tags["x"] != "1" {
		t.Fatalf("tags = %v", got.Tags)
	}

	metadata := must[*backupapi.GetRecoveryPointRestoreMetadataOutput](t)(s.backup.GetRecoveryPointRestoreMetadata(ctx,
		&backupapi.GetRecoveryPointRestoreMetadataInput{BackupVaultName: aws.String("vault"), RecoveryPointArn: j.RecoveryPointArn}))

	created := requireRestored(t, s.restore(t, j.RecoveryPointArn, metadata.RestoreMetadata))
	restored := must[*ec2.DescribeVolumesOutput](t)(s.ec2.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{
		VolumeIds: []string{created[strings.LastIndex(created, "/")+1:]},
	}))

	if v := restored.Volumes[0]; aws.ToInt32(v.Size) != 8 || aws.ToString(v.SnapshotId) != id {
		t.Fatalf("restored volume = %d GiB from %s", aws.ToInt32(v.Size), aws.ToString(v.SnapshotId))
	}

	res := must[*backupapi.DescribeProtectedResourceOutput](t)(s.backup.DescribeProtectedResource(ctx, &backupapi.DescribeProtectedResourceInput{ResourceArn: &arn}))
	if res.LatestRestoreJobCreationDate == nil {
		t.Fatal("the protected resource does not report its restore")
	}

	byResource := must[*backupapi.ListRecoveryPointsByResourceOutput](t)(s.backup.ListRecoveryPointsByResource(ctx, &backupapi.ListRecoveryPointsByResourceInput{ResourceArn: &arn}))
	restores := must[*backupapi.ListRestoreJobsByProtectedResourceOutput](t)(s.backup.ListRestoreJobsByProtectedResource(ctx,
		&backupapi.ListRestoreJobsByProtectedResourceInput{ResourceArn: &arn}))

	if name := byResource.RecoveryPoints[0].BackupVaultName; name != nil {
		t.Fatalf("BackupVaultName = %s, which AWS returns for EC2 and EFS only", *name)
	}

	if len(byResource.RecoveryPoints) != 1 || len(restores.RestoreJobs) != 1 {
		t.Fatalf("%d recovery points and %d restores of the resource, want 1 and 1", len(byResource.RecoveryPoints), len(restores.RestoreJobs))
	}

	if _, err := s.backup.DeleteRecoveryPoint(ctx, &backupapi.DeleteRecoveryPointInput{BackupVaultName: aws.String("vault"), RecoveryPointArn: j.RecoveryPointArn}); err != nil {
		t.Fatal(err)
	}

	_, err := s.ec2.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: []string{id}})
	wantCode(t, err, "InvalidSnapshot.NotFound")

	_, err = s.backup.DescribeRecoveryPoint(ctx, &in)
	wantCode(t, err, "ResourceNotFoundException")
}

// TestEBSRestoreMetadataLimits restores an encrypted volume with metadata that
// a volume made from its snapshot cannot have.
func TestEBSRestoreMetadataLimits(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	vol := must[*ec2.CreateVolumeOutput](t)(s.ec2.CreateVolume(ctx, &ec2.CreateVolumeInput{
		AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(8), Encrypted: aws.Bool(true),
	}))
	j := s.backUp(t, "vault", "arn:aws:ec2:us-east-1:123456789012:volume/"+aws.ToString(vol.VolumeId))
	requireBackedUp(t, j, "EBS")

	_, err := s.backup.StartRestoreJob(ctx, &backupapi.StartRestoreJobInput{
		RecoveryPointArn: j.RecoveryPointArn, IamRoleArn: aws.String(testRole), Metadata: map[string]string{"volumeSize": "7"},
	})
	wantCode(t, err, "InvalidParameterValueException")

	created := requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{"encrypted": "false", "volumeSize": "9"}))
	all := must[*ec2.DescribeVolumesOutput](t)(s.ec2.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{}))

	if len(all.Volumes) != 2 {
		t.Fatalf("%d volumes, want the source and one restored", len(all.Volumes))
	}

	for i := range all.Volumes {
		if v := &all.Volumes[i]; strings.HasSuffix(created, aws.ToString(v.VolumeId)) && (!aws.ToBool(v.Encrypted) || aws.ToInt32(v.Size) != 9) {
			t.Fatalf("restored volume: %d GiB, encrypted %t", aws.ToInt32(v.Size), aws.ToBool(v.Encrypted))
		}
	}
}

func TestEC2BackupAndRestore(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	must[*ec2.CreateKeyPairOutput](t)(s.ec2.CreateKeyPair(ctx, &ec2.CreateKeyPairInput{KeyName: aws.String("ssh")}))

	device := func(name string, size int32, kind ec2types.VolumeType, drop bool) ec2types.BlockDeviceMapping {
		return ec2types.BlockDeviceMapping{DeviceName: &name, Ebs: &ec2types.EbsBlockDevice{
			VolumeSize: &size, VolumeType: kind, DeleteOnTermination: &drop,
		}}
	}
	run := must[*ec2.RunInstancesOutput](t)(s.ec2.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
		KeyName: aws.String("ssh"), BlockDeviceMappings: []ec2types.BlockDeviceMapping{
			device("/dev/sda1", 20, ec2types.VolumeTypeGp2, true), device("/dev/sdf", 30, ec2types.VolumeTypeGp3, false),
		},
	}))
	arn := "arn:aws:ec2:us-east-1:123456789012:instance/" + aws.ToString(run.Instances[0].InstanceId)

	j := s.backUp(t, "vault", arn)
	requireBackedUp(t, j, "EC2")

	byResource := must[*backupapi.ListRecoveryPointsByResourceOutput](t)(s.backup.ListRecoveryPointsByResource(ctx, &backupapi.ListRecoveryPointsByResourceInput{ResourceArn: &arn}))
	if name := aws.ToString(byResource.RecoveryPoints[0].BackupVaultName); name != "vault" {
		t.Fatalf("BackupVaultName = %q, want vault", name)
	}

	created := requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{}))
	got := must[*ec2.DescribeInstancesOutput](t)(s.ec2.DescribeInstances(ctx, &ec2.DescribeInstancesInput{
		InstanceIds: []string{created[strings.LastIndex(created, "/")+1:]},
	}))

	in := got.Reservations[0].Instances[0]
	if in.InstanceType != ec2types.InstanceTypeT3Micro || !strings.HasSuffix(aws.ToString(j.RecoveryPointArn), aws.ToString(in.ImageId)) {
		t.Fatalf("restored instance = %s from %s", in.InstanceType, aws.ToString(in.ImageId))
	}

	if aws.ToString(in.KeyName) != "ssh" {
		t.Errorf("key pair = %q, want the one of the source", aws.ToString(in.KeyName))
	}

	want := s.volumes(t, aws.ToString(run.Instances[0].InstanceId))
	if disks := s.volumes(t, aws.ToString(in.InstanceId)); len(want) != 2 || !maps.Equal(disks, want) {
		t.Fatalf("restored volumes = %v, want %v", disks, want)
	}
}

func TestRDSAndAuroraBackupAndRestore(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	db := must[*rds.CreateDBInstanceOutput](t)(s.rds.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("db1"), DBInstanceClass: aws.String("db.t3.medium"), Engine: aws.String("postgres"),
		AllocatedStorage: aws.Int32(20), MasterUsername: aws.String("root"), MasterUserPassword: aws.String("password123"),
	}))
	cluster := must[*rds.CreateDBClusterOutput](t)(s.rds.CreateDBCluster(ctx, &rds.CreateDBClusterInput{
		DBClusterIdentifier: aws.String("c1"), Engine: aws.String("aurora-postgresql"),
		MasterUsername: aws.String("root"), MasterUserPassword: aws.String("password123"),
	}))

	j := s.backUp(t, "vault", aws.ToString(db.DBInstance.DBInstanceArn))
	requireBackedUp(t, j, "RDS")

	if !strings.HasPrefix(aws.ToString(j.RecoveryPointArn), "arn:aws:rds:us-east-1:123456789012:snapshot:awsbackup:job-") {
		t.Fatalf("recovery point ARN = %s", aws.ToString(j.RecoveryPointArn))
	}

	requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{"DBInstanceIdentifier": "db2"}))

	got := must[*rds.DescribeDBInstancesOutput](t)(s.rds.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{DBInstanceIdentifier: aws.String("db2")}))
	if class := aws.ToString(got.DBInstances[0].DBInstanceClass); class != "db.t3.medium" {
		t.Fatalf("restored class = %s", class)
	}

	j = s.backUp(t, "vault", aws.ToString(cluster.DBCluster.DBClusterArn))
	requireBackedUp(t, j, "Aurora")
	requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{"DBClusterIdentifier": "c2"}))
	must[*rds.DescribeDBClustersOutput](t)(s.rds.DescribeDBClusters(ctx, &rds.DescribeDBClustersInput{DBClusterIdentifier: aws.String("c2")}))
}

// TestEncryptedDatabaseBackup checks that the job and the recovery point of an
// encrypted instance or cluster say so and name its key.
func TestEncryptedDatabaseBackup(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	key := aws.String("arn:aws:kms:us-east-1:123456789012:key/11111111-2222-3333-4444-555555555555")
	db := must[*rds.CreateDBInstanceOutput](t)(s.rds.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("db1"), DBInstanceClass: aws.String("db.t3.medium"), Engine: aws.String("postgres"),
		AllocatedStorage: aws.Int32(20), MasterUsername: aws.String("root"), MasterUserPassword: aws.String("password123"),
		StorageEncrypted: aws.Bool(true), KmsKeyId: key,
	}))
	cluster := must[*rds.CreateDBClusterOutput](t)(s.rds.CreateDBCluster(ctx, &rds.CreateDBClusterInput{
		DBClusterIdentifier: aws.String("c1"), Engine: aws.String("aurora-postgresql"),
		MasterUsername: aws.String("root"), MasterUserPassword: aws.String("password123"),
		StorageEncrypted: aws.Bool(true), KmsKeyId: key,
	}))

	for i, arn := range []*string{db.DBInstance.DBInstanceArn, cluster.DBCluster.DBClusterArn} {
		j := s.backUp(t, "vault", aws.ToString(arn))
		if j.State != backuptypes.BackupJobStateCompleted || !j.IsEncrypted {
			t.Errorf("job of %s = %s, encrypted %t", aws.ToString(arn), j.State, j.IsEncrypted)
		}

		p := must[*backupapi.DescribeRecoveryPointOutput](t)(s.backup.DescribeRecoveryPoint(ctx, &backupapi.DescribeRecoveryPointInput{
			BackupVaultName: aws.String("vault"), RecoveryPointArn: j.RecoveryPointArn,
		}))
		if !p.IsEncrypted || aws.ToString(p.EncryptionKeyArn) != aws.ToString(key) {
			t.Errorf("recovery point of %s: encrypted %t with %q", aws.ToString(arn), p.IsEncrypted, aws.ToString(p.EncryptionKeyArn))
		}

		id := []string{"DBInstanceIdentifier", "DBClusterIdentifier"}[i]
		requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{id: "restored"}))
	}

	instances := must[*rds.DescribeDBInstancesOutput](t)(s.rds.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{DBInstanceIdentifier: aws.String("restored")}))
	if got := instances.DBInstances[0]; !aws.ToBool(got.StorageEncrypted) || aws.ToString(got.KmsKeyId) != *key {
		t.Errorf("restored instance: encrypted %t with %q", aws.ToBool(got.StorageEncrypted), aws.ToString(got.KmsKeyId))
	}

	clusters := must[*rds.DescribeDBClustersOutput](t)(s.rds.DescribeDBClusters(ctx, &rds.DescribeDBClustersInput{DBClusterIdentifier: aws.String("restored")}))
	if got := clusters.DBClusters[0]; !aws.ToBool(got.StorageEncrypted) || aws.ToString(got.KmsKeyId) != *key {
		t.Errorf("restored cluster: encrypted %t with %q", aws.ToBool(got.StorageEncrypted), aws.ToString(got.KmsKeyId))
	}
}

// TestDeleteEC2BackupWithCopiedImage checks that a recovery point can be deleted
// while a copy of its image uses the same snapshot, and that the copy keeps it.
func TestDeleteEC2BackupWithCopiedImage(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	run := must[*ec2.RunInstancesOutput](t)(s.ec2.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
	}))
	j := s.backUp(t, "vault", "arn:aws:ec2:us-east-1:123456789012:instance/"+aws.ToString(run.Instances[0].InstanceId))
	requireBackedUp(t, j, "EC2")

	_, image, _ := strings.Cut(aws.ToString(j.RecoveryPointArn), "::image/")
	copied := must[*ec2.CopyImageOutput](t)(s.ec2.CopyImage(ctx, &ec2.CopyImageInput{
		Name: aws.String("copy"), SourceImageId: &image, SourceRegion: aws.String("us-east-1"),
	}))

	must[*backupapi.DeleteRecoveryPointOutput](t)(s.backup.DeleteRecoveryPoint(ctx, &backupapi.DeleteRecoveryPointInput{
		BackupVaultName: aws.String("vault"), RecoveryPointArn: j.RecoveryPointArn,
	}))

	_, err := s.backup.DescribeRecoveryPoint(ctx, &backupapi.DescribeRecoveryPointInput{
		BackupVaultName: aws.String("vault"), RecoveryPointArn: j.RecoveryPointArn,
	})
	wantCode(t, err, "ResourceNotFoundException")

	left := must[*ec2.DescribeImagesOutput](t)(s.ec2.DescribeImages(ctx, &ec2.DescribeImagesInput{ImageIds: []string{aws.ToString(copied.ImageId)}}))

	devices := left.Images[0].BlockDeviceMappings
	if len(devices) == 0 {
		t.Fatal("the copied image has no snapshot, so this test checks nothing")
	}

	for _, d := range devices {
		must[*ec2.DescribeSnapshotsOutput](t)(s.ec2.DescribeSnapshots(ctx, &ec2.DescribeSnapshotsInput{SnapshotIds: []string{aws.ToString(d.Ebs.SnapshotId)}}))
	}
}

func TestEFSBackupAndRestore(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	fs := must[*efs.CreateFileSystemOutput](t)(s.efs.CreateFileSystem(ctx, &efs.CreateFileSystemInput{CreationToken: aws.String("t")}))

	j := s.backUp(t, "vault", aws.ToString(fs.FileSystemArn))
	requireBackedUp(t, j, "EFS")

	created := requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{"file-system-id": aws.ToString(fs.FileSystemId), "newFileSystem": "true"}))
	if created == aws.ToString(fs.FileSystemArn) || !strings.Contains(created, ":file-system/fs-") {
		t.Fatalf("created %s", created)
	}

	missing := aws.ToString(fs.FileSystemArn) + "0"
	_, err := s.backup.StartBackupJob(ctx, &backupapi.StartBackupJobInput{BackupVaultName: aws.String("vault"), ResourceArn: &missing, IamRoleArn: aws.String(testRole)})
	wantCode(t, err, "ResourceNotFoundException")
}

// TestEFSARNWithoutID sends ARNs whose last segment is empty, with and without a
// file system that could be picked by mistake.
func TestEFSARNWithoutID(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	start := func(arn string) error {
		_, err := s.backup.StartBackupJob(ctx, &backupapi.StartBackupJobInput{
			BackupVaultName: aws.String("vault"), ResourceArn: &arn, IamRoleArn: aws.String(testRole),
		})

		return err
	}

	const prefix = "arn:aws:elasticfilesystem:us-east-1:123456789012:file-system/"

	wantCode(t, start(prefix), "InvalidParameterValueException")
	wantCode(t, start(prefix+"fs-1/"), "ResourceNotFoundException")

	fs := must[*efs.CreateFileSystemOutput](t)(s.efs.CreateFileSystem(ctx, &efs.CreateFileSystemInput{CreationToken: aws.String("t")}))

	wantCode(t, start(prefix), "InvalidParameterValueException")
	wantCode(t, start(prefix+"fs-1/"), "ResourceNotFoundException")
	wantCode(t, start(aws.ToString(fs.FileSystemArn)+"/"), "ResourceNotFoundException")
}

// TestVaultLockOverWire checks a governance lock and the -1 lifecycle through the
// SDK.
func TestVaultLockOverWire(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	table := s.table(t, "orders")
	started := must[*backupapi.StartBackupJobOutput](t)(s.backup.StartBackupJob(ctx, &backupapi.StartBackupJobInput{
		BackupVaultName: aws.String("vault"), ResourceArn: &table, IamRoleArn: aws.String(testRole),
		Lifecycle: &backuptypes.Lifecycle{DeleteAfterDays: aws.Int64(-1), MoveToColdStorageAfterDays: aws.Int64(-1)},
	}))

	p := must[*backupapi.DescribeRecoveryPointOutput](t)(s.backup.DescribeRecoveryPoint(ctx, &backupapi.DescribeRecoveryPointInput{
		BackupVaultName: aws.String("vault"), RecoveryPointArn: started.RecoveryPointArn,
	}))
	if p.CalculatedLifecycle != nil && (p.CalculatedLifecycle.DeleteAt != nil || p.CalculatedLifecycle.MoveToColdStorageAt != nil) {
		t.Fatalf("calculated lifecycle = %+v, want no dates", p.CalculatedLifecycle)
	}

	must[*backupapi.PutBackupVaultLockConfigurationOutput](t)(s.backup.PutBackupVaultLockConfiguration(ctx,
		&backupapi.PutBackupVaultLockConfigurationInput{BackupVaultName: aws.String("vault"), MinRetentionDays: aws.Int64(30)}))

	del := &backupapi.DeleteRecoveryPointInput{BackupVaultName: aws.String("vault"), RecoveryPointArn: started.RecoveryPointArn}
	_, err := s.backup.DeleteRecoveryPoint(ctx, del)
	wantCode(t, err, "InvalidRequestException")

	_, err = s.backup.UpdateRecoveryPointLifecycle(ctx, &backupapi.UpdateRecoveryPointLifecycleInput{
		BackupVaultName: aws.String("vault"), RecoveryPointArn: started.RecoveryPointArn,
		Lifecycle: &backuptypes.Lifecycle{DeleteAfterDays: aws.Int64(1)},
	})
	wantCode(t, err, "InvalidRequestException")

	must[*backupapi.DeleteBackupVaultLockConfigurationOutput](t)(s.backup.DeleteBackupVaultLockConfiguration(ctx,
		&backupapi.DeleteBackupVaultLockConfigurationInput{BackupVaultName: aws.String("vault")}))
	must[*backupapi.DeleteRecoveryPointOutput](t)(s.backup.DeleteRecoveryPoint(ctx, del))
	must[*backupapi.DeleteBackupVaultOutput](t)(s.backup.DeleteBackupVault(ctx, &backupapi.DeleteBackupVaultInput{BackupVaultName: aws.String("vault")}))
}

// TestPlanKeepsNoExpiryLifecycle stores -1 in a rule and its copy action.
func TestPlanKeepsNoExpiryLifecycle(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	never := &backuptypes.Lifecycle{DeleteAfterDays: aws.Int64(-1), MoveToColdStorageAfterDays: aws.Int64(-1)}

	in := samplePlanInput("forever")
	in.Rules[0].Lifecycle = never
	in.Rules[0].CopyActions = []backuptypes.CopyAction{{
		DestinationBackupVaultArn: aws.String("arn:aws:backup:us-west-2:123456789012:backup-vault:copies"), Lifecycle: never,
	}}

	created := must[*backupapi.CreateBackupPlanOutput](t)(c.CreateBackupPlan(ctx, &backupapi.CreateBackupPlanInput{BackupPlan: in}))
	must[*backupapi.UpdateBackupPlanOutput](t)(c.UpdateBackupPlan(ctx, &backupapi.UpdateBackupPlanInput{BackupPlanId: created.BackupPlanId, BackupPlan: in}))

	rule := must[*backupapi.GetBackupPlanOutput](t)(c.GetBackupPlan(ctx, &backupapi.GetBackupPlanInput{BackupPlanId: created.BackupPlanId})).BackupPlan.Rules[0]
	for _, lc := range []*backuptypes.Lifecycle{rule.Lifecycle, rule.CopyActions[0].Lifecycle} {
		if aws.ToInt64(lc.DeleteAfterDays) != -1 || aws.ToInt64(lc.MoveToColdStorageAfterDays) != -1 {
			t.Fatalf("lifecycle = %+v, want -1 kept", lc)
		}
	}
}

func TestCrossRegionCopy(t *testing.T) {
	provider := cloudemu.NewAWS()
	east := serve(t, provider)
	west := serve(t, awsprovider.NewRegional(provider.Globals(), config.WithRegion("us-west-2")))
	ctx := context.Background()

	east.vault(t, "vault")
	dst := west.vault(t, "copies")

	vol := must[*ec2.CreateVolumeOutput](t)(east.ec2.CreateVolume(ctx, &ec2.CreateVolumeInput{AvailabilityZone: aws.String("us-east-1a"), Size: aws.Int32(4)}))
	run := must[*ec2.RunInstancesOutput](t)(east.ec2.RunInstances(ctx, &ec2.RunInstancesInput{ImageId: aws.String("ami-12345678"), MinCount: aws.Int32(1), MaxCount: aws.Int32(1)}))
	db := must[*rds.CreateDBInstanceOutput](t)(east.rds.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("db1"), DBInstanceClass: aws.String("db.t3.medium"), Engine: aws.String("postgres"),
		AllocatedStorage: aws.Int32(20), MasterUsername: aws.String("root"), MasterUserPassword: aws.String("password123"),
	}))

	for _, tc := range []struct {
		arn      string
		metadata map[string]string
	}{
		{east.table(t, "orders"), map[string]string{"targetTableName": "orders"}},
		{"arn:aws:ec2:us-east-1:123456789012:volume/" + aws.ToString(vol.VolumeId), map[string]string{"availabilityZone": "us-west-2b"}},
		{"arn:aws:ec2:us-east-1:123456789012:instance/" + aws.ToString(run.Instances[0].InstanceId), map[string]string{}},
		{aws.ToString(db.DBInstance.DBInstanceArn), map[string]string{"DBInstanceIdentifier": "db1"}},
	} {
		j := east.backUp(t, "vault", tc.arn)

		started := must[*backupapi.StartCopyJobOutput](t)(east.backup.StartCopyJob(ctx, &backupapi.StartCopyJobInput{
			RecoveryPointArn: j.RecoveryPointArn, SourceBackupVaultName: aws.String("vault"), DestinationBackupVaultArn: &dst, IamRoleArn: aws.String(testRole),
		}))
		c := must[*backupapi.DescribeCopyJobOutput](t)(east.backup.DescribeCopyJob(ctx, &backupapi.DescribeCopyJobInput{CopyJobId: started.CopyJobId})).CopyJob

		if c.State != backuptypes.CopyJobStateCompleted || !strings.Contains(aws.ToString(c.DestinationRecoveryPointArn), ":us-west-2:") {
			t.Fatalf("copy of %s = %s to %s (%s)", tc.arn, c.State, aws.ToString(c.DestinationRecoveryPointArn), aws.ToString(c.StatusMessage))
		}

		if created := requireRestored(t, west.restore(t, c.DestinationRecoveryPointArn, tc.metadata)); !strings.Contains(created, ":us-west-2:") {
			t.Fatalf("restored %s in the wrong Region", created)
		}
	}

	if west.items(t, "orders") != 1 {
		t.Fatal("the copied table lost its item")
	}

	copies := must[*backupapi.ListRecoveryPointsByBackupVaultOutput](t)(west.backup.ListRecoveryPointsByBackupVault(ctx, &backupapi.ListRecoveryPointsByBackupVaultInput{BackupVaultName: aws.String("copies")}))
	if len(copies.RecoveryPoints) != 4 {
		t.Fatalf("%d copies, want 4", len(copies.RecoveryPoints))
	}

	_, err := east.backup.StartCopyJob(ctx, &backupapi.StartCopyJobInput{
		RecoveryPointArn: aws.String("arn:aws:backup:us-east-1:123456789012:recovery-point:none"), SourceBackupVaultName: aws.String("vault"),
		DestinationBackupVaultArn: &dst, IamRoleArn: aws.String(testRole),
	})
	wantCode(t, err, "ResourceNotFoundException")
}

func TestJobListsAndErrors(t *testing.T) {
	s := serve(t, cloudemu.NewAWS(fixedClock()))
	ctx := context.Background()
	s.vault(t, "vault")
	table := s.table(t, "orders")

	for range 3 {
		s.backUp(t, "vault", table)
	}

	var ids []string

	pages := backupapi.NewListBackupJobsPaginator(s.backup, &backupapi.ListBackupJobsInput{
		MaxResults: aws.Int32(2), ByResourceArn: &table, ByCreatedAfter: aws.Time(testTime.Add(-time.Hour)),
	})
	for pages.HasMorePages() {
		for _, j := range must[*backupapi.ListBackupJobsOutput](t)(pages.NextPage(ctx)).BackupJobs {
			ids = append(ids, aws.ToString(j.BackupJobId))
		}
	}

	if len(ids) != 3 {
		t.Fatalf("paged through %d jobs, want 3", len(ids))
	}

	_, err := s.backup.ListBackupJobs(ctx, &backupapi.ListBackupJobsInput{ByState: "DONE"})
	wantCode(t, err, "InvalidParameterValueException")
	_, err = s.backup.StopBackupJob(ctx, &backupapi.StopBackupJobInput{BackupJobId: &ids[0]})
	wantCode(t, err, "InvalidRequestException")
	_, err = s.backup.DescribeBackupJob(ctx, &backupapi.DescribeBackupJobInput{BackupJobId: aws.String("nope")})
	wantCode(t, err, "ResourceNotFoundException")
	_, err = s.backup.DeleteBackupVault(ctx, &backupapi.DeleteBackupVaultInput{BackupVaultName: aws.String("vault")})
	wantCode(t, err, "InvalidRequestException")

	types := must[*backupapi.GetSupportedResourceTypesOutput](t)(s.backup.GetSupportedResourceTypes(ctx, &backupapi.GetSupportedResourceTypesInput{}))
	protected := must[*backupapi.ListProtectedResourcesOutput](t)(s.backup.ListProtectedResources(ctx, &backupapi.ListProtectedResourcesInput{}))
	inVault := must[*backupapi.ListProtectedResourcesByBackupVaultOutput](t)(s.backup.ListProtectedResourcesByBackupVault(ctx,
		&backupapi.ListProtectedResourcesByBackupVaultInput{BackupVaultName: aws.String("vault")}))

	if len(types.ResourceTypes) == 0 || len(protected.Results) != 1 || len(inVault.Results) != 1 {
		t.Fatalf("%d types, %d and %d protected resources", len(types.ResourceTypes), len(protected.Results), len(inVault.Results))
	}

	metrics := must[*cloudwatch.ListMetricsOutput](t)(cloudwatch.NewFromConfig(s.cfg).ListMetrics(ctx, &cloudwatch.ListMetricsInput{
		Namespace: aws.String("AWS/Backup"), MetricName: aws.String("NumberOfBackupJobsCompleted"),
		Dimensions: []cwtypes.DimensionFilter{{Name: aws.String("BackupVaultName"), Value: aws.String("vault")}},
	}))
	if len(metrics.Metrics) != 1 {
		t.Fatalf("%d NumberOfBackupJobsCompleted metrics, want 1", len(metrics.Metrics))
	}
}

func TestUnsupportedBackupOptionsOverWire(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")
	table := s.table(t, "orders")

	for name, in := range map[string]backupapi.StartBackupJobInput{
		"index":      {Index: backuptypes.IndexEnabled},
		"air gapped": {LogicallyAirGappedBackupVaultArn: aws.String("arn:aws:backup:us-east-1:123456789012:backup-vault:lag")},
	} {
		in.BackupVaultName, in.ResourceArn, in.IamRoleArn = aws.String("vault"), &table, aws.String(testRole)

		_, err := s.backup.StartBackupJob(ctx, &in)
		if err == nil {
			t.Fatalf("%s: no error", name)
		}

		wantCode(t, err, "InvalidRequestException")
	}
}

func TestStopBackupJobOverWire(t *testing.T) {
	s := serve(t, cloudemu.NewAWS(fixedClock(), config.WithAsyncSettle()))
	ctx := context.Background()
	s.vault(t, "vault")

	j := s.backUp(t, "vault", s.table(t, "orders"))
	if j.State != backuptypes.BackupJobStateCreated {
		t.Fatalf("state = %s, want CREATED", j.State)
	}

	must[*backupapi.StopBackupJobOutput](t)(s.backup.StopBackupJob(ctx, &backupapi.StopBackupJobInput{BackupJobId: j.BackupJobId}))

	j = must[*backupapi.DescribeBackupJobOutput](t)(s.backup.DescribeBackupJob(ctx, &backupapi.DescribeBackupJobInput{BackupJobId: j.BackupJobId}))
	if j.State != backuptypes.BackupJobStateAborted {
		t.Fatalf("state = %s, want ABORTED", j.State)
	}
}

func TestSettingsOverWire(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()

	must[*backupapi.UpdateGlobalSettingsOutput](t)(s.backup.UpdateGlobalSettings(ctx, &backupapi.UpdateGlobalSettingsInput{
		GlobalSettings: map[string]string{"isCrossAccountBackupEnabled": "true"},
	}))

	g := must[*backupapi.DescribeGlobalSettingsOutput](t)(s.backup.DescribeGlobalSettings(ctx, &backupapi.DescribeGlobalSettingsInput{}))
	if len(g.GlobalSettings) != 1 || g.GlobalSettings["isCrossAccountBackupEnabled"] != "true" || g.LastUpdateTime == nil {
		t.Fatalf("global settings = %v", g.GlobalSettings)
	}

	_, err := s.backup.UpdateGlobalSettings(ctx, &backupapi.UpdateGlobalSettingsInput{GlobalSettings: map[string]string{"x": "true"}})
	wantCode(t, err, "InvalidParameterValueException")

	must[*backupapi.UpdateRegionSettingsOutput](t)(s.backup.UpdateRegionSettings(ctx, &backupapi.UpdateRegionSettingsInput{
		ResourceTypeOptInPreference: map[string]bool{"EBS": false}, ResourceTypeManagementPreference: map[string]bool{"DynamoDB": false},
	}))

	r := must[*backupapi.DescribeRegionSettingsOutput](t)(s.backup.DescribeRegionSettings(ctx, &backupapi.DescribeRegionSettingsInput{}))
	if r.ResourceTypeOptInPreference["EBS"] || !r.ResourceTypeOptInPreference["EFS"] || r.ResourceTypeManagementPreference["DynamoDB"] {
		t.Fatalf("Region settings = %v %v", r.ResourceTypeOptInPreference, r.ResourceTypeManagementPreference)
	}

	// Without full management the recovery point is DynamoDB's own backup.
	s.vault(t, "vault")

	if j := s.backUp(t, "vault", s.table(t, "orders")); !strings.HasPrefix(aws.ToString(j.RecoveryPointArn), "arn:aws:dynamodb:") {
		t.Fatalf("recovery point ARN = %s", aws.ToString(j.RecoveryPointArn))
	}
}

func TestLegalHoldOverWire(t *testing.T) {
	s := serve(t, cloudemu.NewAWS(fixedClock()))
	ctx := context.Background()
	s.vault(t, "vault")
	j := s.backUp(t, "vault", s.table(t, "orders"))

	h := must[*backupapi.CreateLegalHoldOutput](t)(s.backup.CreateLegalHold(ctx, &backupapi.CreateLegalHoldInput{
		Title: aws.String("case"), Description: aws.String("d"),
		RecoveryPointSelection: &backuptypes.RecoveryPointSelection{
			VaultNames: []string{"vault"},
			DateRange:  &backuptypes.DateRange{FromDate: aws.Time(testTime.Add(-time.Hour)), ToDate: aws.Time(testTime)},
		},
	}))

	points := must[*backupapi.ListRecoveryPointsByLegalHoldOutput](t)(s.backup.ListRecoveryPointsByLegalHold(ctx, &backupapi.ListRecoveryPointsByLegalHoldInput{LegalHoldId: h.LegalHoldId}))
	if len(points.RecoveryPoints) != 1 {
		t.Fatalf("the hold covers %d recovery points, want 1", len(points.RecoveryPoints))
	}

	del := &backupapi.DeleteRecoveryPointInput{BackupVaultName: aws.String("vault"), RecoveryPointArn: j.RecoveryPointArn}
	_, err := s.backup.DeleteRecoveryPoint(ctx, del)
	wantCode(t, err, "InvalidRequestException")

	cancel := &backupapi.CancelLegalHoldInput{LegalHoldId: h.LegalHoldId, CancelDescription: aws.String("over"), RetainRecordInDays: aws.Int64(30)}
	must[*backupapi.CancelLegalHoldOutput](t)(s.backup.CancelLegalHold(ctx, cancel))
	_, err = s.backup.CancelLegalHold(ctx, cancel)
	wantCode(t, err, "InvalidResourceStateException")

	got := must[*backupapi.GetLegalHoldOutput](t)(s.backup.GetLegalHold(ctx, &backupapi.GetLegalHoldInput{LegalHoldId: h.LegalHoldId}))
	if got.Status != backuptypes.LegalHoldStatusCanceled || got.RetainRecordUntil == nil || got.RecoveryPointSelection.DateRange == nil {
		t.Fatalf("hold = %+v", got)
	}

	must[*backupapi.DeleteRecoveryPointOutput](t)(s.backup.DeleteRecoveryPoint(ctx, del))
}

func TestAuditOverWire(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()

	created := must[*backupapi.CreateFrameworkOutput](t)(s.backup.CreateFramework(ctx, &backupapi.CreateFrameworkInput{
		FrameworkName: aws.String("fw"), FrameworkTags: map[string]string{"a": "b"},
		FrameworkControls: []backuptypes.FrameworkControl{{
			ControlName:            aws.String("BACKUP_PLAN_MIN_FREQUENCY_AND_MIN_RETENTION_CHECK"),
			ControlInputParameters: []backuptypes.ControlInputParameter{{ParameterName: aws.String("requiredRetentionDays"), ParameterValue: aws.String("35")}},
			ControlScope:           &backuptypes.ControlScope{ComplianceResourceTypes: []string{"EBS"}},
		}},
	}))

	f := must[*backupapi.DescribeFrameworkOutput](t)(s.backup.DescribeFramework(ctx, &backupapi.DescribeFrameworkInput{FrameworkName: aws.String("fw")}))
	if aws.ToString(f.DeploymentStatus) != "COMPLETED" || f.FrameworkControls[0].ControlScope.ComplianceResourceTypes[0] != "EBS" {
		t.Fatalf("framework = %+v", f)
	}

	if tags := must[*backupapi.ListTagsOutput](t)(s.backup.ListTags(ctx, &backupapi.ListTagsInput{ResourceArn: created.FrameworkArn})); tags.Tags["a"] != "b" {
		t.Fatalf("tags = %v", tags.Tags)
	}

	if l := must[*backupapi.ListFrameworksOutput](t)(s.backup.ListFrameworks(ctx, &backupapi.ListFrameworksInput{MaxResults: aws.Int32(1)})); l.Frameworks[0].NumberOfControls != 1 {
		t.Fatalf("frameworks = %+v", l.Frameworks)
	}

	must[*backupapi.CreateReportPlanOutput](t)(s.backup.CreateReportPlan(ctx, &backupapi.CreateReportPlanInput{
		ReportPlanName:        aws.String("rp"),
		ReportDeliveryChannel: &backuptypes.ReportDeliveryChannel{S3BucketName: aws.String("b"), Formats: []string{"JSON"}},
		ReportSetting:         &backuptypes.ReportSetting{ReportTemplate: aws.String("BACKUP_JOB_REPORT")},
	}))
	must[*backupapi.UpdateReportPlanOutput](t)(s.backup.UpdateReportPlan(ctx, &backupapi.UpdateReportPlanInput{
		ReportPlanName: aws.String("rp"), ReportPlanDescription: aws.String("weekly"),
	}))

	rp := must[*backupapi.DescribeReportPlanOutput](t)(s.backup.DescribeReportPlan(ctx, &backupapi.DescribeReportPlanInput{ReportPlanName: aws.String("rp")})).ReportPlan
	if aws.ToString(rp.ReportPlanDescription) != "weekly" || rp.ReportDeliveryChannel.Formats[0] != "JSON" {
		t.Fatalf("report plan = %+v", rp)
	}

	must[*backupapi.DeleteReportPlanOutput](t)(s.backup.DeleteReportPlan(ctx, &backupapi.DeleteReportPlanInput{ReportPlanName: aws.String("rp")}))
	_, err := s.backup.DescribeReportPlan(ctx, &backupapi.DescribeReportPlanInput{ReportPlanName: aws.String("rp")})
	wantCode(t, err, "ResourceNotFoundException")
}

func TestRestoreTestingOverWire(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	name := aws.String("plan")

	must[*backupapi.CreateRestoreTestingPlanOutput](t)(s.backup.CreateRestoreTestingPlan(ctx, &backupapi.CreateRestoreTestingPlanInput{
		RestoreTestingPlan: &backuptypes.RestoreTestingPlanForCreate{
			RestoreTestingPlanName: name, ScheduleExpression: aws.String("cron(0 1 ? * * *)"),
			RecoveryPointSelection: &backuptypes.RestoreTestingRecoveryPointSelection{
				Algorithm: backuptypes.RestoreTestingRecoveryPointSelectionAlgorithmLatestWithinWindow, IncludeVaults: []string{"*"},
				RecoveryPointTypes: []backuptypes.RestoreTestingRecoveryPointType{backuptypes.RestoreTestingRecoveryPointTypeSnapshot},
			},
		},
	}))
	must[*backupapi.CreateRestoreTestingSelectionOutput](t)(s.backup.CreateRestoreTestingSelection(ctx, &backupapi.CreateRestoreTestingSelectionInput{
		RestoreTestingPlanName: name,
		RestoreTestingSelection: &backuptypes.RestoreTestingSelectionForCreate{
			RestoreTestingSelectionName: aws.String("sel"), IamRoleArn: aws.String(testRole), ProtectedResourceType: aws.String("EBS"),
			ProtectedResourceArns: []string{"*"},
		},
	}))
	must[*backupapi.UpdateRestoreTestingPlanOutput](t)(s.backup.UpdateRestoreTestingPlan(ctx, &backupapi.UpdateRestoreTestingPlanInput{
		RestoreTestingPlanName: name, RestoreTestingPlan: &backuptypes.RestoreTestingPlanForUpdate{StartWindowHours: 5},
	}))
	must[*backupapi.UpdateRestoreTestingSelectionOutput](t)(s.backup.UpdateRestoreTestingSelection(ctx, &backupapi.UpdateRestoreTestingSelectionInput{
		RestoreTestingPlanName: name, RestoreTestingSelectionName: aws.String("sel"),
		RestoreTestingSelection: &backuptypes.RestoreTestingSelectionForUpdate{ValidationWindowHours: 3},
	}))

	p := must[*backupapi.GetRestoreTestingPlanOutput](t)(s.backup.GetRestoreTestingPlan(ctx, &backupapi.GetRestoreTestingPlanInput{RestoreTestingPlanName: name})).RestoreTestingPlan
	if p.StartWindowHours != 5 || p.RecoveryPointSelection.SelectionWindowDays != 30 {
		t.Fatalf("plan = %+v", p)
	}

	sel := must[*backupapi.GetRestoreTestingSelectionOutput](t)(s.backup.GetRestoreTestingSelection(ctx,
		&backupapi.GetRestoreTestingSelectionInput{RestoreTestingPlanName: name, RestoreTestingSelectionName: aws.String("sel")})).RestoreTestingSelection
	if sel.ValidationWindowHours != 3 || sel.ProtectedResourceArns[0] != "*" {
		t.Fatalf("selection = %+v", sel)
	}

	_, err := s.backup.DeleteRestoreTestingPlan(ctx, &backupapi.DeleteRestoreTestingPlanInput{RestoreTestingPlanName: name})
	wantCode(t, err, "InvalidRequestException")
	must[*backupapi.DeleteRestoreTestingSelectionOutput](t)(s.backup.DeleteRestoreTestingSelection(ctx,
		&backupapi.DeleteRestoreTestingSelectionInput{RestoreTestingPlanName: name, RestoreTestingSelectionName: aws.String("sel")}))
	must[*backupapi.DeleteRestoreTestingPlanOutput](t)(s.backup.DeleteRestoreTestingPlan(ctx, &backupapi.DeleteRestoreTestingPlanInput{RestoreTestingPlanName: name}))
}

func TestPlanTemplateRoundTrip(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()

	plan := must[*backupapi.CreateBackupPlanOutput](t)(s.backup.CreateBackupPlan(ctx, &backupapi.CreateBackupPlanInput{BackupPlan: samplePlanInput("daily")}))
	doc := must[*backupapi.ExportBackupPlanTemplateOutput](t)(s.backup.ExportBackupPlanTemplate(ctx, &backupapi.ExportBackupPlanTemplateInput{BackupPlanId: plan.BackupPlanId}))
	got := must[*backupapi.GetBackupPlanFromJSONOutput](t)(s.backup.GetBackupPlanFromJSON(ctx, &backupapi.GetBackupPlanFromJSONInput{BackupPlanTemplateJson: doc.BackupPlanTemplateJson}))

	if aws.ToString(got.BackupPlan.BackupPlanName) != "daily" || aws.ToString(got.BackupPlan.Rules[0].RuleId) == "" {
		t.Fatalf("plan = %+v", got.BackupPlan)
	}

	_, err := s.backup.GetBackupPlanFromJSON(ctx, &backupapi.GetBackupPlanFromJSONInput{BackupPlanTemplateJson: aws.String("{")})
	wantCode(t, err, "InvalidParameterValueException")
}

// TestBucketsNamedLikeBackupPaths checks that the generic Backup roots are not
// taken away from S3.
func TestBucketsNamedLikeBackupPaths(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	client := s3.NewFromConfig(s.cfg, func(o *s3.Options) { o.UsePathStyle = true })

	for _, bucket := range []string{"resources", "backup-jobs", "legal-holds", "audit"} {
		must[*s3.CreateBucketOutput](t)(client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &bucket}))
		must[*s3.PutObjectOutput](t)(client.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: aws.String("k"), Body: strings.NewReader("x")}))
		must[*s3.ListObjectsV2Output](t)(client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &bucket}))
	}

	// A presigned URL carries no Authorization header.
	signed := must[*http.Response](t)(http.Get(mustPresign(t, client, "resources", "k")))
	defer signed.Body.Close()

	if body := must[[]byte](t)(io.ReadAll(signed.Body)); signed.StatusCode != http.StatusOK || string(body) != "x" {
		t.Fatalf("presigned GET = %d with body %q, want the object", signed.StatusCode, body)
	}
}

func mustPresign(t *testing.T, client *s3.Client, bucket, key string) string {
	t.Helper()

	req, err := s3.NewPresignClient(client).PresignGetObject(context.Background(), &s3.GetObjectInput{Bucket: &bucket, Key: &key})
	if err != nil {
		t.Fatal(err)
	}

	return req.URL
}

// TestRestoreWithReturnedMetadata restores with exactly what
// GetRecoveryPointRestoreMetadata returned, the way the documentation suggests.
func TestRestoreWithReturnedMetadata(t *testing.T) {
	s := serve(t, cloudemu.NewAWS())
	ctx := context.Background()
	s.vault(t, "vault")

	metadata := func(point *string) map[string]string {
		t.Helper()

		return must[*backupapi.GetRecoveryPointRestoreMetadataOutput](t)(s.backup.GetRecoveryPointRestoreMetadata(ctx,
			&backupapi.GetRecoveryPointRestoreMetadataInput{BackupVaultName: aws.String("vault"), RecoveryPointArn: point})).RestoreMetadata
	}

	for _, in := range []ec2.CreateVolumeInput{
		{Size: aws.Int32(10), VolumeType: ec2types.VolumeTypeGp2},
		{Size: aws.Int32(100), VolumeType: ec2types.VolumeTypeIo1, Iops: aws.Int32(500)},
		{Size: aws.Int32(500), VolumeType: ec2types.VolumeTypeSt1},
		{Size: aws.Int32(10), VolumeType: ec2types.VolumeTypeGp3, Iops: aws.Int32(4000), Throughput: aws.Int32(250), Encrypted: aws.Bool(true)},
	} {
		in.AvailabilityZone = aws.String("us-east-1a")
		vol := must[*ec2.CreateVolumeOutput](t)(s.ec2.CreateVolume(ctx, &in))
		j := s.backUp(t, "vault", "arn:aws:ec2:us-east-1:123456789012:volume/"+aws.ToString(vol.VolumeId))
		created := requireRestored(t, s.restore(t, j.RecoveryPointArn, metadata(j.RecoveryPointArn)))

		v := must[*ec2.DescribeVolumesOutput](t)(s.ec2.DescribeVolumes(ctx, &ec2.DescribeVolumesInput{
			VolumeIds: []string{created[strings.LastIndex(created, "/")+1:]},
		})).Volumes[0]
		if v.VolumeType != in.VolumeType || aws.ToInt32(v.Iops) != aws.ToInt32(vol.Iops) || aws.ToBool(v.Encrypted) != aws.ToBool(in.Encrypted) {
			t.Fatalf("restored %s with %d IOPS, want %s with %d", v.VolumeType, aws.ToInt32(v.Iops), in.VolumeType, aws.ToInt32(vol.Iops))
		}

		// Another volume type must not inherit the performance of the source.
		requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{"availabilityZone": "us-east-1a", "volumeType": "gp2"}))
	}

	db := must[*rds.CreateDBInstanceOutput](t)(s.rds.CreateDBInstance(ctx, &rds.CreateDBInstanceInput{
		DBInstanceIdentifier: aws.String("db1"), DBInstanceClass: aws.String("db.m5.large"), Engine: aws.String("mysql"),
		AllocatedStorage: aws.Int32(20), MasterUsername: aws.String("root"), MasterUserPassword: aws.String("password123"),
		DeletionProtection: aws.Bool(true), Port: aws.Int32(3310),
	}))
	j := s.backUp(t, "vault", aws.ToString(db.DBInstance.DBInstanceArn))
	in := metadata(j.RecoveryPointArn)
	in["DBInstanceIdentifier"] = "db2"
	requireRestored(t, s.restore(t, j.RecoveryPointArn, in))
	requireRestored(t, s.restore(t, j.RecoveryPointArn, map[string]string{"dbinstanceidentifier": "db3"}))

	for name, protected := range map[string]bool{"db2": true, "db3": false} {
		got := must[*rds.DescribeDBInstancesOutput](t)(s.rds.DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{DBInstanceIdentifier: &name})).DBInstances[0]
		if aws.ToString(got.DBInstanceClass) != "db.m5.large" || aws.ToBool(got.DeletionProtection) != protected || aws.ToInt32(got.Endpoint.Port) != 3310 {
			t.Fatalf("%s = %s, protected %t, port %d", name, aws.ToString(got.DBInstanceClass), aws.ToBool(got.DeletionProtection), aws.ToInt32(got.Endpoint.Port))
		}
	}

	run := must[*ec2.RunInstancesOutput](t)(s.ec2.RunInstances(ctx, &ec2.RunInstancesInput{
		ImageId: aws.String("ami-12345678"), InstanceType: ec2types.InstanceTypeT3Micro, MinCount: aws.Int32(1), MaxCount: aws.Int32(1),
	}))
	j = s.backUp(t, "vault", "arn:aws:ec2:us-east-1:123456789012:instance/"+aws.ToString(run.Instances[0].InstanceId))
	requireRestored(t, s.restore(t, j.RecoveryPointArn, metadata(j.RecoveryPointArn)))
}
