package aws

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/providers/aws/backup"
	"github.com/stackshy/cloudemu/v2/providers/aws/dynamodb"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	"github.com/stackshy/cloudemu/v2/providers/aws/efs"
	"github.com/stackshy/cloudemu/v2/providers/aws/rds"
	"github.com/stackshy/cloudemu/v2/providers/aws/sns"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	efsdriver "github.com/stackshy/cloudemu/v2/services/efs/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// wireBackup connects AWS Backup to the services whose resources it backs up.
func wireBackup(p *Provider) {
	clusters := clusterBackup{p.RDS.Mock}

	p.Backup.SetResourceBackend(backup.TypeDynamoDB, tableBackup{p.DynamoDB.Mock})
	p.Backup.SetResourceBackend(backup.TypeEBS, volumeBackup{ec2: p.EC2.Mock, region: p.Region, account: p.AccountID})
	p.Backup.SetResourceBackend(backup.TypeEC2, instanceBackup{ec2: p.EC2.Mock, region: p.Region, account: p.AccountID})
	p.Backup.SetResourceBackend(backup.TypeEFS, fileSystemBackup{p.EFS.Mock})
	p.Backup.SetResourceBackend(backup.TypeRDS, databaseBackup{p.RDS.Mock})
	// Aurora, DocumentDB and Neptune clusters share the RDS cluster ARN format.
	p.Backup.SetResourceBackend(backup.TypeAurora, clusters)
	p.Backup.SetResourceBackend(backup.TypeDocumentDB, clusters)
	p.Backup.SetResourceBackend(backup.TypeNeptune, clusters)
}

// snsStringType is the data type of a text message attribute.
const snsStringType = "String"

// Restore metadata of a DB instance, named like the RDS API parameters.
const (
	dbInstanceClass   = "DBInstanceClass"
	dbPort            = "Port"
	dbMultiAZ         = "MultiAZ"
	dbStorageType     = "StorageType"
	dbIops            = "Iops"
	dbSubnetGroup     = "DBSubnetGroupName"
	dbPublic          = "PubliclyAccessible"
	dbMinorUpgrade    = "AutoMinorVersionUpgrade"
	dbDeleteProtected = "DeletionProtection"
)

// backupTopics sends vault notifications to SNS topics.
type backupTopics struct{ m *sns.Mock }

func (b backupTopics) PublishBackupNotification(
	ctx context.Context, topicArn, subject, message string, attributes map[string]string,
) error {
	entries := make(map[string]notifdriver.MessageAttribute, len(attributes))
	for k, v := range attributes {
		entries[k] = notifdriver.MessageAttribute{DataType: snsStringType, Value: v}
	}

	_, err := b.m.Publish(ctx, notifdriver.PublishInput{
		TopicID: lastSegment(topicArn, ":"), Subject: subject, Message: message, Attributes: attributes, AttributeEntries: entries,
	})

	return err
}

// lastSegment returns what follows the last sep in s.
func lastSegment(s, sep string) string { return s[strings.LastIndex(s, sep)+1:] }

// snapshotID is the identifier AWS Backup gives an RDS snapshot it takes.
func snapshotID(jobID string) string { return "awsbackup:job-" + jobID }

// afterMarker returns what follows the first occurrence of marker in s.
func afterMarker(s, marker string) string {
	_, rest, _ := strings.Cut(s, marker)

	return rest
}

// only returns the resource found by its id. The list is empty when the resource
// was deleted while it was being looked up.
func only[T any](found []T, err error) (*T, error) {
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, cerrors.New(cerrors.NotFound, "resource not found")
	}

	return &found[0], nil
}

func wrongRegionBackend() error {
	return cerrors.New(cerrors.Internal, "the destination Region has no matching backup backend")
}

// setting returns a restore metadata value, falling back to the value recorded
// when the resource was backed up.
func setting(req *backup.RestoreRequest, name string) string {
	if v := req.Lookup(name); v != "" {
		return v
	}

	original := backup.RestoreRequest{Metadata: req.Original}

	return original.Lookup(name)
}

func intSetting(req *backup.RestoreRequest, name string) (int, error) {
	v := setting(req, name)
	if v == "" {
		return 0, nil
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "Invalid restore metadata %s: %s", name, v)
	}

	return n, nil
}

func boolSetting(req *backup.RestoreRequest, name string, fallback bool) (bool, error) {
	v := setting(req, name)
	if v == "" {
		return fallback, nil
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, cerrors.Newf(cerrors.InvalidArgument, "Invalid restore metadata %s: %s", name, v)
	}

	return b, nil
}

// tableBackup backs up DynamoDB tables with DynamoDB's own backups.
type tableBackup struct{ m *dynamodb.Mock }

func (b tableBackup) Describe(ctx context.Context, resourceArn string) (*backup.Resource, error) {
	name := afterMarker(resourceArn, ":table/")

	if _, err := b.m.DescribeTable(ctx, name); err != nil {
		return nil, err
	}

	tags, err := b.m.ListTagsOfResource(ctx, name)
	if err != nil {
		return nil, err
	}

	size, err := b.m.TableSizeBytes(ctx, name)
	if err != nil {
		return nil, err
	}

	return &backup.Resource{
		Name: name, SizeBytes: size, Encrypted: true, Tags: tags, RestoreMetadata: map[string]string{"encryptionType": "Default"},
	}, nil
}

func (b tableBackup) Capture(ctx context.Context, resourceArn, jobID string, _ map[string]string) (string, error) {
	info, err := b.m.CreateAWSBackup(ctx, afterMarker(resourceArn, ":table/"), "awsbackup_"+jobID)

	return info.BackupArn, err
}

func (b tableBackup) CopyTo(
	ctx context.Context, snapshotArn, jobID string, _ map[string]string, dst backup.ResourceBackend,
) (string, error) {
	to, ok := dst.(tableBackup)
	if !ok {
		return "", wrongRegionBackend()
	}

	info, err := to.m.ImportBackupFrom(ctx, b.m, snapshotArn, "awsbackup_"+jobID)

	return info.BackupArn, err
}

func (b tableBackup) Restore(ctx context.Context, req *backup.RestoreRequest) (string, error) {
	target := req.Lookup("targetTableName")
	if target == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "Restore metadata targetTableName is required")
	}

	if err := b.m.RestoreTableFromBackup(ctx, req.SnapshotArn, target); err != nil {
		return "", err
	}

	if len(req.Tags) > 0 {
		if err := b.m.TagResource(ctx, target, req.Tags); err != nil {
			return "", err
		}
	}

	table, err := b.m.DescribeTable(ctx, target)
	if err != nil {
		return "", err
	}

	return table.TableArn, nil
}

func (b tableBackup) Discard(ctx context.Context, snapshotArn string) error {
	_, err := b.m.DeleteBackup(ctx, snapshotArn)

	return err
}

const bytesPerGiB = 1 << 30

// volumeBackup backs up EBS volumes with EBS snapshots.
type volumeBackup struct {
	ec2             *ec2.Mock
	region, account string
}

func (b volumeBackup) arn(kind, id string) string {
	return idgen.AWSARN("ec2", b.region, "", kind+"/"+id)
}

func (b volumeBackup) Describe(ctx context.Context, resourceArn string) (*backup.Resource, error) {
	v, err := only(b.ec2.DescribeVolumes(ctx, []string{afterMarker(resourceArn, ":volume/")}))
	if err != nil {
		return nil, err
	}

	return &backup.Resource{
		Name: v.Tags["Name"], SizeBytes: int64(v.Size) * bytesPerGiB, Encrypted: v.Encrypted, KmsKeyArn: v.KmsKeyID, Tags: v.Tags,
		RestoreMetadata: map[string]string{
			"volumeId": v.ID, "volumeSize": strconv.Itoa(v.Size), propVolumeType: v.VolumeType, propIOPS: strconv.Itoa(v.IOPS),
			propThroughput: strconv.Itoa(v.Throughput), propVolumeEncrypted: strconv.FormatBool(v.Encrypted), "kmsKeyId": v.KmsKeyID,
			"availabilityZone": v.AvailabilityZone,
		},
	}, nil
}

func (b volumeBackup) Capture(ctx context.Context, resourceArn, jobID string, tags map[string]string) (string, error) {
	snap, err := b.ec2.CreateSnapshot(ctx, computedriver.SnapshotConfig{
		VolumeID: afterMarker(resourceArn, ":volume/"), Description: snapshotDescription(jobID), Tags: tags,
	})
	if err != nil {
		return "", err
	}

	return b.arn("snapshot", snap.ID), nil
}

func snapshotDescription(jobID string) string {
	return "This snapshot is created by the AWS Backup service. Job " + jobID
}

func (b volumeBackup) CopyTo(
	ctx context.Context, snapshotArn, jobID string, tags map[string]string, dst backup.ResourceBackend,
) (string, error) {
	to, ok := dst.(volumeBackup)
	if !ok {
		return "", wrongRegionBackend()
	}

	snap, err := only(b.ec2.DescribeSnapshots(ctx, []string{lastSegment(snapshotArn, "/")}))
	if err != nil {
		return "", err
	}

	return to.arn("snapshot", to.ec2.ImportSnapshot(ctx, snap, snapshotDescription(jobID), tags).ID), nil
}

func (b volumeBackup) Restore(ctx context.Context, req *backup.RestoreRequest) (string, error) {
	if strings.Contains(strings.ToUpper(req.Lookup("restoreType")), "FILE") {
		return "", cerrors.New(cerrors.FailedPrecondition, "cloudemu does not emulate file-level restores")
	}

	snapshot, err := only(b.ec2.DescribeSnapshots(ctx, []string{lastSegment(req.SnapshotArn, "/")}))
	if err != nil {
		return "", err
	}

	cfg := computedriver.VolumeConfig{
		SnapshotID: snapshot.ID, VolumeType: setting(req, propVolumeType), AvailabilityZone: req.Lookup("availabilityZone"),
		KmsKeyID: req.Lookup("kmsKeyId"), Tags: req.Tags,
	}

	if cfg.Size, cfg.Encrypted, err = volumeShape(req, snapshot); err != nil {
		return "", err
	}

	// Performance recorded for one volume type does not fit another one.
	perf := req
	if t := req.Lookup(propVolumeType); t != "" && t != req.Original[propVolumeType] {
		perf = &backup.RestoreRequest{Metadata: req.Metadata}
	}

	if cfg.IOPS, err = intSetting(perf, propIOPS); err != nil {
		return "", err
	}

	if cfg.Throughput, err = intSetting(perf, propThroughput); err != nil {
		return "", err
	}

	v, err := b.ec2.CreateVolume(ctx, cfg)
	if err != nil {
		return "", err
	}

	return b.volumeARN(v.ID), nil
}

// volumeShape returns the size and encryption of a volume made from a snapshot.
// The volume cannot be smaller than the snapshot, and one made from an encrypted
// snapshot is always encrypted.
func volumeShape(req *backup.RestoreRequest, snapshot *computedriver.SnapshotInfo) (size int, encrypted bool, err error) {
	size, err = intSetting(req, "volumeSize")
	if err != nil {
		return 0, false, err
	}

	if size != 0 && size < snapshot.Size {
		return 0, false, cerrors.Newf(cerrors.InvalidArgument,
			"Invalid restore metadata volumeSize: %d GiB is smaller than the snapshot's %d GiB", size, snapshot.Size)
	}

	encrypted, err = boolSetting(req, propVolumeEncrypted, false)

	return size, encrypted || snapshot.Encrypted, err
}

// volumeARN is the ARN of a volume. Unlike a snapshot ARN it names the account.
func (b volumeBackup) volumeARN(id string) string {
	return idgen.AWSARN("ec2", b.region, b.account, "volume/"+id)
}

func (b volumeBackup) Discard(ctx context.Context, snapshotArn string) error {
	return b.ec2.DeleteSnapshot(ctx, lastSegment(snapshotArn, "/"))
}

// instanceBackup backs up EC2 instances with AMIs.
type instanceBackup struct {
	ec2             *ec2.Mock
	region, account string
}

func (b instanceBackup) imageARN(id string) string {
	return idgen.AWSARN("ec2", b.region, "", "image/"+id)
}

func (b instanceBackup) Describe(ctx context.Context, resourceArn string) (*backup.Resource, error) {
	id := afterMarker(resourceArn, ":instance/")

	found, err := b.ec2.DescribeInstances(ctx, []string{id}, nil)
	if err != nil {
		return nil, err
	}

	if len(found) == 0 || found[0].State == ec2StateTerminated {
		return nil, cerrors.Newf(cerrors.NotFound, "instance %q not found", id)
	}

	volumes, err := b.ec2.DescribeVolumes(ctx, nil)
	if err != nil {
		return nil, err
	}

	var size int64

	for i := range volumes {
		if volumes[i].AttachedTo == id {
			size += int64(volumes[i].Size) * bytesPerGiB
		}
	}

	in := &found[0]

	groups, err := json.Marshal(append([]string{}, in.SecurityGroups...))
	if err != nil {
		return nil, err
	}

	return &backup.Resource{Name: in.Tags["Name"], SizeBytes: size, Tags: in.Tags, RestoreMetadata: map[string]string{
		"InstanceType": in.InstanceType, "SubnetId": in.SubnetID, "KeyName": in.KeyName, "SecurityGroupIds": string(groups),
	}}, nil
}

func (b instanceBackup) Capture(ctx context.Context, resourceArn, jobID string, tags map[string]string) (string, error) {
	img, err := b.ec2.CreateImage(ctx, computedriver.ImageConfig{
		InstanceID: afterMarker(resourceArn, ":instance/"), Name: "AwsBackup_" + jobID, Description: snapshotDescription(jobID), Tags: tags,
	})
	if err != nil {
		return "", err
	}

	return b.imageARN(img.ID), nil
}

func (b instanceBackup) CopyTo(
	ctx context.Context, snapshotArn, jobID string, tags map[string]string, dst backup.ResourceBackend,
) (string, error) {
	to, ok := dst.(instanceBackup)
	if !ok {
		return "", wrongRegionBackend()
	}

	img, err := to.ec2.ImportImageFrom(ctx, b.ec2, lastSegment(snapshotArn, "/"), "AwsBackup_"+jobID, tags)
	if err != nil {
		return "", err
	}

	return to.imageARN(img.ID), nil
}

func (b instanceBackup) Restore(ctx context.Context, req *backup.RestoreRequest) (string, error) {
	image, err := only(b.ec2.DescribeImages(ctx, []string{lastSegment(req.SnapshotArn, "/")}))
	if err != nil {
		return "", err
	}

	cfg := computedriver.InstanceConfig{
		ImageID: image.ID, InstanceType: setting(req, "InstanceType"), SubnetID: req.Lookup("SubnetId"), KeyName: setting(req, "KeyName"),
		IamInstanceProfileName: req.Lookup("IamInstanceProfileName"), Tags: req.Tags, BlockDeviceMappings: imageVolumes(image),
	}

	if groups := req.Lookup("SecurityGroupIds"); groups != "" {
		if err = json.Unmarshal([]byte(groups), &cfg.SecurityGroups); err != nil {
			return "", cerrors.Newf(cerrors.InvalidArgument, "Invalid restore metadata SecurityGroupIds: %s", groups)
		}
	}

	launched, err := b.ec2.RunInstances(ctx, cfg, 1)
	if err != nil {
		return "", err
	}

	return idgen.AWSARN("ec2", b.region, b.account, "instance/"+launched[0].ID), nil
}

// imageVolumes asks for a volume like each one the image was made from.
func imageVolumes(image *computedriver.ImageInfo) []computedriver.BlockDeviceMapping {
	out := make([]computedriver.BlockDeviceMapping, 0, len(image.BlockDeviceMappings))

	for _, d := range image.BlockDeviceMappings {
		out = append(out, computedriver.BlockDeviceMapping{
			DeviceName: d.DeviceName, Boot: d.DeviceName == image.RootDeviceName, AutoDelete: d.DeleteOnTermination,
			Size: d.VolumeSize, Type: d.VolumeType,
		})
	}

	return out
}

// Discard deregisters the image and deletes its snapshots. A snapshot another
// image uses, such as a copy of this one, stays.
func (b instanceBackup) Discard(ctx context.Context, snapshotArn string) error {
	id := lastSegment(snapshotArn, "/")

	image, err := only(b.ec2.DescribeImages(ctx, []string{id}))
	if err != nil {
		return err
	}

	err = b.ec2.DeregisterImage(ctx, id)
	if err != nil {
		return err
	}

	for _, d := range image.BlockDeviceMappings {
		err = b.ec2.DeleteSnapshot(ctx, d.SnapshotID)
		if err != nil && !cerrors.IsNotFound(err) && !cerrors.IsFailedPrecondition(err) {
			return err
		}
	}

	return nil
}

// fileSystemBackup backs up EFS file systems. The emulated ones hold no files,
// so a backup records their configuration and there is no snapshot.
type fileSystemBackup struct{ m *efs.Mock }

// find returns one file system. EFS lists every file system for an empty id.
func (b fileSystemBackup) find(ctx context.Context, id string) (*efsdriver.FileSystem, error) {
	if id == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "A file system id is required")
	}

	return only(b.m.DescribeFileSystems(ctx, id, ""))
}

func (b fileSystemBackup) Describe(ctx context.Context, resourceArn string) (*backup.Resource, error) {
	fs, err := b.find(ctx, afterMarker(resourceArn, ":file-system/"))
	if err != nil {
		return nil, err
	}

	return &backup.Resource{
		Name: fs.Name, SizeBytes: fs.SizeInBytes.Value, Encrypted: fs.Encrypted, KmsKeyArn: fs.KMSKeyID, Tags: fs.Tags,
		RestoreMetadata: map[string]string{
			"file-system-id": fs.FileSystemID, "Encrypted": strconv.FormatBool(fs.Encrypted), "KmsKeyId": fs.KMSKeyID,
			"PerformanceMode": fs.PerformanceMode,
		},
	}, nil
}

func (fileSystemBackup) Capture(context.Context, string, string, map[string]string) (string, error) {
	return "", nil
}

func (fileSystemBackup) CopyTo(context.Context, string, string, map[string]string, backup.ResourceBackend) (string, error) {
	return "", nil
}

func (b fileSystemBackup) Restore(ctx context.Context, req *backup.RestoreRequest) (string, error) {
	if req.Lookup("ItemsToRestore") != "" {
		return "", cerrors.New(cerrors.FailedPrecondition, "cloudemu does not emulate item-level restores")
	}

	isNew, err := boolSetting(req, "newFileSystem", true)
	if err != nil {
		return "", err
	}

	if !isNew {
		return b.existing(ctx, setting(req, "file-system-id"))
	}

	encrypted, err := boolSetting(req, "Encrypted", false)
	if err != nil {
		return "", err
	}

	token := req.Lookup("CreationToken")
	if token == "" {
		token = idgen.UUID()
	}

	fs, err := b.m.CreateFileSystem(ctx, efsdriver.CreateFileSystemInput{
		CreationToken: token, PerformanceMode: setting(req, "PerformanceMode"), Encrypted: encrypted,
		KMSKeyID: req.Lookup("KmsKeyId"), AvailabilityZoneName: req.Lookup("availabilityZoneName"), Tags: req.Tags,
	})
	if err != nil {
		return "", err
	}

	return fs.ARN, nil
}

// existing returns the ARN of the file system a restore writes into. There are no
// files to write.
func (b fileSystemBackup) existing(ctx context.Context, id string) (string, error) {
	fs, err := b.find(ctx, id)
	if err != nil {
		return "", err
	}

	return fs.ARN, nil
}

func (fileSystemBackup) Discard(context.Context, string) error { return nil }

// databaseBackup backs up RDS instances with DB snapshots.
type databaseBackup struct{ m *rds.Mock }

func (b databaseBackup) Describe(ctx context.Context, resourceArn string) (*backup.Resource, error) {
	id := afterMarker(resourceArn, ":db:")

	found, err := b.m.DescribeInstances(ctx, []string{id})
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "DB instance %q not found", id)
	}

	in := &found[0]

	res := &backup.Resource{Name: in.ID, Encrypted: in.StorageEncrypted, KmsKeyArn: in.KmsKeyID, Tags: in.Tags}
	res.RestoreMetadata = map[string]string{
		dbInstanceClass: in.InstanceClass, dbPort: strconv.Itoa(in.Port), dbMultiAZ: strconv.FormatBool(in.MultiAZ),
		dbStorageType: in.StorageType, dbIops: strconv.Itoa(in.Iops), dbSubnetGroup: in.SubnetGroupName,
		dbPublic:          strconv.FormatBool(in.PubliclyAccessible),
		dbMinorUpgrade:    strconv.FormatBool(in.AutoMinorVersionUpgrade),
		dbDeleteProtected: strconv.FormatBool(in.DeletionProtection),
	}

	return res, nil
}

func (b databaseBackup) Capture(ctx context.Context, resourceArn, jobID string, tags map[string]string) (string, error) {
	snap, err := b.m.CreateSnapshot(ctx, rdsdriver.SnapshotConfig{
		ID: snapshotID(jobID), InstanceID: afterMarker(resourceArn, ":db:"), Tags: tags,
	})
	if err != nil {
		return "", err
	}

	return snap.ARN, nil
}

func (b databaseBackup) CopyTo(
	ctx context.Context, snapshotArn, jobID string, tags map[string]string, dst backup.ResourceBackend,
) (string, error) {
	to, ok := dst.(databaseBackup)
	if !ok {
		return "", wrongRegionBackend()
	}

	snap, err := to.m.ImportSnapshotFrom(ctx, b.m, afterMarker(snapshotArn, ":snapshot:"), snapshotID(jobID), tags)
	if err != nil {
		return "", err
	}

	return snap.ARN, nil
}

// Restore takes the parameters of RestoreDBInstanceFromDBSnapshot. One that is
// left out gets that API's default, not the value of the source.
func (b databaseBackup) Restore(ctx context.Context, req *backup.RestoreRequest) (string, error) {
	asked := &backup.RestoreRequest{Metadata: req.Metadata}

	in := rdsdriver.RestoreInstanceInput{
		NewInstanceID: req.Lookup("DBInstanceIdentifier"), SnapshotID: afterMarker(req.SnapshotArn, ":snapshot:"),
		InstanceClass: req.Lookup(dbInstanceClass), StorageType: req.Lookup(dbStorageType),
		SubnetGroupName: req.Lookup(dbSubnetGroup), Tags: req.Tags,
	}

	var err error
	if in.Port, err = intSetting(asked, dbPort); err != nil {
		return "", err
	}

	if in.Iops, err = intSetting(asked, dbIops); err != nil {
		return "", err
	}

	for _, f := range []struct {
		name     string
		fallback bool
		dst      *bool
	}{
		{dbMinorUpgrade, true, &in.AutoMinorVersionUpgrade},
		{dbMultiAZ, false, &in.MultiAZ},
		{dbPublic, false, &in.PubliclyAccessible},
		{dbDeleteProtected, false, &in.DeletionProtection},
	} {
		if *f.dst, err = boolSetting(asked, f.name, f.fallback); err != nil {
			return "", err
		}
	}

	inst, err := b.m.RestoreInstanceFromSnapshot(ctx, in)
	if err != nil {
		return "", err
	}

	return inst.ARN, nil
}

func (b databaseBackup) Discard(ctx context.Context, snapshotArn string) error {
	return b.m.DeleteSnapshot(ctx, afterMarker(snapshotArn, ":snapshot:"))
}

// clusterBackup backs up Aurora, DocumentDB and Neptune clusters with cluster
// snapshots.
type clusterBackup struct{ m *rds.Mock }

// clusterType is the AWS Backup resource type of a cluster engine.
func clusterType(engine string) string {
	switch {
	case engine == "docdb":
		return backup.TypeDocumentDB
	case engine == "neptune":
		return backup.TypeNeptune
	case strings.HasPrefix(engine, "aurora"):
		return backup.TypeAurora
	default:
		// Multi-AZ DB clusters are backed up as RDS.
		return ""
	}
}

func (b clusterBackup) Describe(ctx context.Context, resourceArn string) (*backup.Resource, error) {
	id := afterMarker(resourceArn, ":cluster:")

	found, err := b.m.DescribeClusters(ctx, []string{id})
	if err != nil {
		return nil, err
	}

	if len(found) == 0 {
		return nil, cerrors.Newf(cerrors.NotFound, "DB cluster %q not found", id)
	}

	c := &found[0]

	kind := clusterType(c.Engine)
	if kind == "" {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "cloudemu does not emulate backups of %s clusters", c.Engine)
	}

	return &backup.Resource{
		Type: kind, Name: c.ID, Encrypted: c.StorageEncrypted, KmsKeyArn: c.KmsKeyID, Tags: c.Tags,
		RestoreMetadata: map[string]string{"Engine": c.Engine, "EngineVersion": c.EngineVersion},
	}, nil
}

func (b clusterBackup) Capture(ctx context.Context, resourceArn, jobID string, tags map[string]string) (string, error) {
	snap, err := b.m.CreateClusterSnapshot(ctx, rdsdriver.ClusterSnapshotConfig{
		ID: snapshotID(jobID), ClusterID: afterMarker(resourceArn, ":cluster:"), Tags: tags,
	})
	if err != nil {
		return "", err
	}

	return snap.ARN, nil
}

func (b clusterBackup) CopyTo(
	ctx context.Context, snapshotArn, jobID string, tags map[string]string, dst backup.ResourceBackend,
) (string, error) {
	to, ok := dst.(clusterBackup)
	if !ok {
		return "", wrongRegionBackend()
	}

	snap, err := to.m.ImportClusterSnapshotFrom(ctx, b.m, afterMarker(snapshotArn, ":cluster-snapshot:"), snapshotID(jobID), tags)
	if err != nil {
		return "", err
	}

	return snap.ARN, nil
}

func (b clusterBackup) Restore(ctx context.Context, req *backup.RestoreRequest) (string, error) {
	c, err := b.m.RestoreClusterFromSnapshot(ctx, rdsdriver.RestoreClusterInput{
		NewClusterID: req.Lookup("DBClusterIdentifier"), SnapshotID: afterMarker(req.SnapshotArn, ":cluster-snapshot:"), Tags: req.Tags,
	})
	if err != nil {
		return "", err
	}

	return c.ARN, nil
}

func (b clusterBackup) Discard(ctx context.Context, snapshotArn string) error {
	return b.m.DeleteClusterSnapshot(ctx, afterMarker(snapshotArn, ":cluster-snapshot:"))
}
