package backup

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// Resource types, spelled as the AWS Backup API spells them.
const (
	TypeAurora     = "Aurora"
	TypeDocumentDB = "DocumentDB"
	TypeDynamoDB   = "DynamoDB"
	TypeEBS        = "EBS"
	TypeEC2        = "EC2"
	TypeEFS        = "EFS"
	TypeNeptune    = "Neptune"
	TypeRDS        = "RDS"

	typeCloudFormation     = "CloudFormation"
	typeDSQL               = "DSQL"
	typeEKS                = "EKS"
	typeFSx                = "FSx"
	typeRedshift           = "Redshift"
	typeRedshiftServerless = "Redshift Serverless"
	typeS3                 = "S3"
	typeSAPHANA            = "SAP HANA on Amazon EC2"
	typeStorageGateway     = "Storage Gateway"
	typeTimestream         = "Timestream"
	typeVirtualMachine     = "VirtualMachine"
)

// Resource is what a ResourceBackend reports about a resource to back up.
type Resource struct {
	// Type overrides the type derived from the ARN when set: Aurora, DocumentDB
	// and Neptune clusters share one ARN format.
	Type            string
	Name            string
	SizeBytes       int64
	Encrypted       bool
	KmsKeyArn       string
	Tags            map[string]string
	RestoreMetadata map[string]string
}

// RestoreRequest describes a restore to a ResourceBackend.
type RestoreRequest struct {
	// SnapshotArn is what Capture or CopyTo returned.
	SnapshotArn string
	// Metadata is what the caller passed. Lookup ignores the case of its keys.
	Metadata map[string]string
	// Original is the RestoreMetadata reported when the resource was backed up.
	Original map[string]string
	Tags     map[string]string
}

// Lookup returns a metadata value by name. AWS documents metadata names as not
// case-sensitive.
func (r *RestoreRequest) Lookup(name string) string {
	for k, v := range r.Metadata {
		if strings.EqualFold(k, name) {
			return v
		}
	}

	return ""
}

// ResourceBackend backs up and restores the resources of one service. Calls are
// made without the Mock's lock held.
type ResourceBackend interface {
	// Describe fails with a NotFound error when the resource does not exist.
	Describe(ctx context.Context, resourceArn string) (*Resource, error)
	// Capture takes the service's own snapshot and returns its ARN, or "" when
	// the service has none.
	Capture(ctx context.Context, resourceArn, jobID string, tags map[string]string) (string, error)
	// CopyTo copies a snapshot into dst, the backend of the destination Region.
	CopyTo(ctx context.Context, snapshotArn, jobID string, tags map[string]string, dst ResourceBackend) (string, error)
	// Restore creates a resource from a snapshot and returns its ARN.
	Restore(ctx context.Context, req *RestoreRequest) (string, error)
	// Discard deletes a snapshot.
	Discard(ctx context.Context, snapshotArn string) error
}

// SetResourceBackend wires the service that backs up a resource type. The
// provider factory calls it before the mock serves requests. Jobs for a type
// without a backend fail.
func (m *Mock) SetResourceBackend(resourceType string, b ResourceBackend) {
	m.backends[resourceType] = b
}

// supportedTypes is what GetSupportedResourceTypes returns.
func supportedTypes() []string {
	return []string{
		TypeAurora, typeCloudFormation, TypeDocumentDB, typeDSQL, TypeDynamoDB, TypeEBS, TypeEC2, TypeEFS, typeEKS,
		typeFSx, TypeNeptune, TypeRDS, typeRedshift, typeRedshiftServerless, typeS3, typeSAPHANA, typeStorageGateway,
		typeTimestream, typeVirtualMachine,
	}
}

// ARN services and resource prefixes that several resource types share.
const (
	serviceEC2        = "ec2"
	serviceRDS        = "rds"
	prefixCluster     = "cluster:"
	prefixClusterPath = "cluster/"
)

// arnType pairs the service and resource prefix of an ARN with a resource type.
type arnType struct {
	service, prefix, resourceType string
}

func arnTypes() []arnType {
	return []arnType{
		{"dynamodb", "table/", TypeDynamoDB},
		{serviceEC2, "volume/", TypeEBS},
		{serviceEC2, "instance/", TypeEC2},
		{"elasticfilesystem", "file-system/", TypeEFS},
		{serviceRDS, "db:", TypeRDS},
		{serviceRDS, prefixCluster, TypeAurora},
		{"s3", "", typeS3},
		{"fsx", "", typeFSx},
		{"cloudformation", "stack/", typeCloudFormation},
		{"dsql", prefixClusterPath, typeDSQL},
		{"eks", prefixClusterPath, typeEKS},
		{"redshift", prefixCluster, typeRedshift},
		{"redshift-serverless", "", typeRedshiftServerless},
		{"ssm-sap", "", typeSAPHANA},
		{"storagegateway", "gateway/", typeStorageGateway},
		{"timestream", "database/", typeTimestream},
		{"backup-gateway", "vm/", typeVirtualMachine},
	}
}

// arnFields is the number of colon-separated fields of an ARN.
const arnFields = 6

// parsedARN holds the fields of an ARN this package reads.
type parsedARN struct {
	service, region, account, resource string
}

func parseARN(arn string) (parsedARN, bool) {
	p := strings.SplitN(arn, ":", arnFields)
	if len(p) != arnFields || p[0] != "arn" || p[2] == "" || p[5] == "" {
		return parsedARN{}, false
	}

	return parsedARN{service: p[2], region: p[3], account: p[4], resource: p[5]}, true
}

// resourceTypeOf derives the AWS Backup resource type from a resource ARN. It
// returns "" for an unsupported type and for an ARN that names no resource.
func resourceTypeOf(a parsedARN) string {
	for _, t := range arnTypes() {
		if a.service == t.service && strings.HasPrefix(a.resource, t.prefix) && a.resource != t.prefix {
			return t.resourceType
		}
	}

	return ""
}

// managed reports whether AWS Backup fully manages backups of a type, which
// gives them an arn:aws:backup recovery-point ARN. The caller holds m.mu.
func (m *Mock) managed(resourceType string) bool {
	switch resourceType {
	case TypeDynamoDB:
		return m.region.Load().ManagementPreference[TypeDynamoDB]
	case TypeEFS:
		return true
	default:
		return false
	}
}

// supportsCold reports whether a recovery point can move to cold storage. EBS
// snapshots only do so when the lifecycle opts in to archiving them.
func supportsCold(resourceType string, managed bool, lc *driver.Lifecycle) bool {
	switch resourceType {
	case TypeDynamoDB:
		return managed
	case TypeEBS:
		return lc.OptInToArchiveForSupportedResources != nil && *lc.OptInToArchiveForSupportedResources
	case TypeEFS:
		return true
	default:
		return false
	}
}

// supportsCopy reports whether recovery points of a type can be copied. DynamoDB
// ones can only when AWS Backup fully manages them.
func supportsCopy(resourceType string, managed bool) bool {
	return resourceType != TypeDynamoDB || managed
}
