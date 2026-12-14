package redshift

import (
	"encoding/xml"
	"sort"
	"strconv"

	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// Redshift query-protocol responses are wrapped in <FooResponse> with a
// <FooResult> child and a trailing <ResponseMetadata>. The structures below
// mirror the AWS-published XML closely enough that aws-sdk-go-v2's Redshift
// unmarshalers consume them without complaint.

type responseMetadata struct {
	RequestID string `xml:"RequestId"`
}

type endpointXML struct {
	Address string `xml:"Address,omitempty"`
	Port    int    `xml:"Port,omitempty"`
}

type tagXML struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type tagsXML struct {
	Tag []tagXML `xml:"Tag,omitempty"`
}

type vpcSecurityGroupXML struct {
	VpcSecurityGroupID string `xml:"VpcSecurityGroupId"`
	Status             string `xml:"Status"`
}

type vpcSecurityGroupsXML struct {
	VpcSecurityGroup []vpcSecurityGroupXML `xml:"VpcSecurityGroup,omitempty"`
}

type clusterSecurityGroupXML struct {
	ClusterSecurityGroupName string `xml:"ClusterSecurityGroupName"`
	Status                   string `xml:"Status"`
}

type clusterSecurityGroupsXML struct {
	ClusterSecurityGroup []clusterSecurityGroupXML `xml:"ClusterSecurityGroup,omitempty"`
}

type elasticIPStatusXML struct {
	ElasticIP string `xml:"ElasticIp"`
	Status    string `xml:"Status"`
}

type clusterXML struct {
	ClusterIdentifier         string `xml:"ClusterIdentifier"`
	ClusterNamespaceArn       string `xml:"ClusterNamespaceArn"`
	ClusterStatus             string `xml:"ClusterStatus"`
	ClusterAvailabilityStatus string `xml:"ClusterAvailabilityStatus"`
	// AvailabilityZoneRelocationStatus is always "disabled": AZ relocation is not
	// modeled. Terraform's create/restore path unconditionally waits for this to
	// resolve to "enabled"/"disabled", so an unset value hangs the waiter.
	AvailabilityZoneRelocationStatus string `xml:"AvailabilityZoneRelocationStatus"`
	MultiAZ                          string `xml:"MultiAZ"`
	// AllowVersionUpgrade echoes the cluster's stored value (AWS default true),
	// so a caller-set value round-trips instead of always reporting the default.
	AllowVersionUpgrade bool `xml:"AllowVersionUpgrade"`
	// AutomatedSnapshotRetentionPeriod / PreferredMaintenanceWindow carry the
	// cluster's stored values so a user-set retention or maintenance window
	// round-trips instead of always reporting the create-time default (which
	// would drift the moment terraform changes either attribute).
	AutomatedSnapshotRetentionPeriod int    `xml:"AutomatedSnapshotRetentionPeriod"`
	PreferredMaintenanceWindow       string `xml:"PreferredMaintenanceWindow,omitempty"`
	ManualSnapshotRetentionPeriod    int    `xml:"ManualSnapshotRetentionPeriod"`
	// MaintenanceTrackName echoes the cluster's stored value (AWS default
	// "current").
	MaintenanceTrackName   string                     `xml:"MaintenanceTrackName"`
	ClusterVersion         string                     `xml:"ClusterVersion,omitempty"`
	MasterUsername         string                     `xml:"MasterUsername,omitempty"`
	DBName                 string                     `xml:"DBName,omitempty"`
	Endpoint               *endpointXML               `xml:"Endpoint,omitempty"`
	ClusterCreateTime      string                     `xml:"ClusterCreateTime,omitempty"`
	ClusterSubnetGroupName string                     `xml:"ClusterSubnetGroupName,omitempty"`
	VpcSecurityGroups      *vpcSecurityGroupsXML      `xml:"VpcSecurityGroups,omitempty"`
	ClusterSecurityGroups  *clusterSecurityGroupsXML  `xml:"ClusterSecurityGroups,omitempty"`
	Tags                   *tagsXML                   `xml:"Tags,omitempty"`
	NodeType               string                     `xml:"NodeType,omitempty"`
	NumberOfNodes          int                        `xml:"NumberOfNodes,omitempty"`
	Encrypted              bool                       `xml:"Encrypted"`
	KmsKeyID               string                     `xml:"KmsKeyId,omitempty"`
	PubliclyAccessible     bool                       `xml:"PubliclyAccessible"`
	AvailabilityZone       string                     `xml:"AvailabilityZone,omitempty"`
	VpcID                  string                     `xml:"VpcId,omitempty"`
	ElasticIPStatus        *elasticIPStatusXML        `xml:"ElasticIpStatus,omitempty"`
	ClusterParameterGroups *clusterParameterGroupsXML `xml:"ClusterParameterGroups,omitempty"`
	ClusterNodes           *clusterNodesXML           `xml:"ClusterNodes,omitempty"`
	IamRoles               *clusterIAMRolesXML        `xml:"IamRoles,omitempty"`
	DefaultIamRoleArn      string                     `xml:"DefaultIamRoleArn,omitempty"`
}

type clusterParameterGroupStatusXML struct {
	ParameterGroupName   string `xml:"ParameterGroupName"`
	ParameterApplyStatus string `xml:"ParameterApplyStatus"`
}

type clusterParameterGroupsXML struct {
	ClusterParameterGroup []clusterParameterGroupStatusXML `xml:"ClusterParameterGroup,omitempty"`
}

type clusterNodeXML struct {
	NodeRole         string `xml:"NodeRole"`
	PrivateIPAddress string `xml:"PrivateIPAddress"`
	PublicIPAddress  string `xml:"PublicIPAddress,omitempty"`
}

type clusterNodesXML struct {
	Member []clusterNodeXML `xml:"member,omitempty"`
}

type snapshotXML struct {
	SnapshotIdentifier         string  `xml:"SnapshotIdentifier"`
	SnapshotArn                string  `xml:"SnapshotArn"`
	ClusterIdentifier          string  `xml:"ClusterIdentifier"`
	ClusterVersion             string  `xml:"ClusterVersion,omitempty"`
	Status                     string  `xml:"Status"`
	SnapshotType               string  `xml:"SnapshotType,omitempty"`
	SnapshotCreateTime         string  `xml:"SnapshotCreateTime,omitempty"`
	NodeType                   string  `xml:"NodeType,omitempty"`
	NumberOfNodes              int     `xml:"NumberOfNodes,omitempty"`
	Encrypted                  bool    `xml:"Encrypted"`
	KmsKeyID                   string  `xml:"KmsKeyId,omitempty"`
	TotalBackupSizeInMegaBytes float64 `xml:"TotalBackupSizeInMegaBytes,omitempty"`
	// ManualSnapshotRetentionPeriod is always sent: -1 means kept forever.
	ManualSnapshotRetentionPeriod int `xml:"ManualSnapshotRetentionPeriod"`
	// ManualSnapshotRemainingDays is left out for -1 retention, as AWS does.
	ManualSnapshotRemainingDays *int     `xml:"ManualSnapshotRemainingDays,omitempty"`
	Tags                        *tagsXML `xml:"Tags,omitempty"`
}

// Result wrappers, one per Action.

type clusterResult struct {
	Cluster clusterXML `xml:"Cluster"`
}

type clustersResult struct {
	Clusters clustersXML `xml:"Clusters"`
	Marker   string      `xml:"Marker,omitempty"`
}

type clustersXML struct {
	Cluster []clusterXML `xml:"Cluster,omitempty"`
}

type snapshotResult struct {
	Snapshot snapshotXML `xml:"Snapshot"`
}

type snapshotsResult struct {
	Snapshots snapshotsXML `xml:"Snapshots"`
	Marker    string       `xml:"Marker,omitempty"`
}

type snapshotsXML struct {
	Snapshot []snapshotXML `xml:"Snapshot,omitempty"`
}

type createClusterResponse struct {
	XMLName  xml.Name         `xml:"CreateClusterResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"CreateClusterResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type describeClustersResponse struct {
	XMLName  xml.Name         `xml:"DescribeClustersResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clustersResult   `xml:"DescribeClustersResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type modifyClusterResponse struct {
	XMLName  xml.Name         `xml:"ModifyClusterResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"ModifyClusterResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type modifyClusterIamRolesResponse struct {
	XMLName  xml.Name         `xml:"ModifyClusterIamRolesResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"ModifyClusterIamRolesResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type clusterIAMRoleXML struct {
	IamRoleArn  string `xml:"IamRoleArn"`
	ApplyStatus string `xml:"ApplyStatus"`
}

type clusterIAMRolesXML struct {
	ClusterIamRole []clusterIAMRoleXML `xml:"ClusterIamRole"`
}

// iamRoleInSync is the ApplyStatus of an associated role; role changes apply
// immediately, so the transient adding/removing states are not modeled.
const iamRoleInSync = "in-sync"

func toIAMRolesXML(roles []string) *clusterIAMRolesXML {
	if len(roles) == 0 {
		return nil
	}

	out := &clusterIAMRolesXML{ClusterIamRole: make([]clusterIAMRoleXML, 0, len(roles))}
	for _, arn := range roles {
		out.ClusterIamRole = append(out.ClusterIamRole, clusterIAMRoleXML{IamRoleArn: arn, ApplyStatus: iamRoleInSync})
	}

	return out
}

type deleteClusterResponse struct {
	XMLName  xml.Name         `xml:"DeleteClusterResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"DeleteClusterResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type rebootClusterResponse struct {
	XMLName  xml.Name         `xml:"RebootClusterResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"RebootClusterResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type restoreFromClusterSnapshotResponse struct {
	XMLName  xml.Name         `xml:"RestoreFromClusterSnapshotResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"RestoreFromClusterSnapshotResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type createClusterSnapshotResponse struct {
	XMLName  xml.Name         `xml:"CreateClusterSnapshotResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   snapshotResult   `xml:"CreateClusterSnapshotResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type describeClusterSnapshotsResponse struct {
	XMLName  xml.Name         `xml:"DescribeClusterSnapshotsResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   snapshotsResult  `xml:"DescribeClusterSnapshotsResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type modifyClusterSnapshotResponse struct {
	XMLName  xml.Name         `xml:"ModifyClusterSnapshotResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   snapshotResult   `xml:"ModifyClusterSnapshotResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type deleteClusterSnapshotResponse struct {
	XMLName  xml.Name         `xml:"DeleteClusterSnapshotResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   snapshotResult   `xml:"DeleteClusterSnapshotResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type pauseClusterResponse struct {
	XMLName  xml.Name         `xml:"PauseClusterResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"PauseClusterResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type resumeClusterResponse struct {
	XMLName  xml.Name         `xml:"ResumeClusterResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Result   clusterResult    `xml:"ResumeClusterResult"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type clusterCredentialsResult struct {
	DBUser     string `xml:"DbUser"`
	DBPassword string `xml:"DbPassword"`
	Expiration string `xml:"Expiration"`
}

type getClusterCredentialsResponse struct {
	XMLName  xml.Name                 `xml:"GetClusterCredentialsResponse"`
	Xmlns    string                   `xml:"xmlns,attr"`
	Result   clusterCredentialsResult `xml:"GetClusterCredentialsResult"`
	Metadata responseMetadata         `xml:"ResponseMetadata"`
}

// loggingStatusResult mirrors the AWS LoggingStatus shape. Audit logging is not
// modeled, so LoggingEnabled is always false and the S3/log-export fields stay
// empty.
type loggingStatusResult struct {
	LoggingEnabled bool `xml:"LoggingEnabled"`
}

type describeLoggingStatusResponse struct {
	XMLName  xml.Name            `xml:"DescribeLoggingStatusResponse"`
	Xmlns    string              `xml:"xmlns,attr"`
	Result   loggingStatusResult `xml:"DescribeLoggingStatusResult"`
	Metadata responseMetadata    `xml:"ResponseMetadata"`
}

// ClusterAvailabilityStatus values (the availability of the cluster for
// queries), distinct from ClusterStatus (the lifecycle state). Terraform's
// aws_redshift_cluster create/update/delete waiters poll this field, not
// ClusterStatus: the create/update waiters wait for "Available" and treat
// "Modifying"/"Unavailable"/"Maintenance" as pending, so a cluster that never
// reports ClusterAvailabilityStatus hangs the waiter to timeout.
const (
	availabilityAvailable   = "Available"
	availabilityModifying   = "Modifying"
	availabilityUnavailable = "Unavailable"

	// azRelocationDisabled is the terminal AvailabilityZoneRelocationStatus for a
	// cluster with AZ relocation off (the only mode modeled).
	azRelocationDisabled = "disabled"

	// defaultManualSnapshotRetainNone is the AWS account default reported for
	// ManualSnapshotRetentionPeriod, which is not modeled, so terraform's
	// matching schema default does not perpetually drift.
	defaultManualSnapshotRetainNone = -1

	// multiAZDisabled is the Redshift MultiAZ value for a single-AZ cluster, the
	// only mode modeled. The field is an "Enabled"/"Disabled" string (not a bool);
	// terraform rejects any other value, including an empty one.
	multiAZDisabled = "Disabled"
)

// clusterAvailabilityStatus derives the ClusterAvailabilityStatus (query
// availability) from the ClusterStatus (lifecycle state): an available cluster
// is "Available"; transient lifecycle states (creating/modifying/deleting/…)
// map to "Modifying" so terraform's waiter keeps polling; a paused or otherwise
// non-serving cluster is "Unavailable".
func clusterAvailabilityStatus(state string) string {
	switch state {
	case rdbdriver.StateAvailable:
		return availabilityAvailable
	case rdbdriver.StateCreating, rdbdriver.StateModifying, rdbdriver.StateDeleting:
		return availabilityModifying
	default:
		return availabilityUnavailable
	}
}

// toClusterXML converts a driver Cluster to its XML representation.
func toClusterXML(cluster *rdbdriver.Cluster) clusterXML {
	return clusterXML{
		ClusterIdentifier:                cluster.ID,
		ClusterNamespaceArn:              cluster.ARN,
		ClusterStatus:                    cluster.State,
		ClusterAvailabilityStatus:        clusterAvailabilityStatus(cluster.State),
		AvailabilityZoneRelocationStatus: azRelocationDisabled,
		MultiAZ:                          multiAZDisabled,
		AllowVersionUpgrade:              cluster.AllowVersionUpgrade,
		AutomatedSnapshotRetentionPeriod: cluster.AutomatedSnapshotRetentionPeriod,
		PreferredMaintenanceWindow:       cluster.PreferredMaintenanceWindow,
		ManualSnapshotRetentionPeriod:    defaultManualSnapshotRetainNone,
		MaintenanceTrackName:             cluster.MaintenanceTrackName,
		ClusterVersion:                   cluster.EngineVersion,
		MasterUsername:                   cluster.MasterUsername,
		DBName:                           cluster.DatabaseName,
		Endpoint:                         &endpointXML{Address: cluster.Endpoint, Port: cluster.Port},
		ClusterCreateTime:                cluster.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		ClusterSubnetGroupName:           cluster.SubnetGroupName,
		VpcSecurityGroups:                toVpcSGsXML(cluster.VPCSecurityGroups),
		ClusterSecurityGroups:            toClusterSGsXML(cluster.ClusterSecurityGroups),
		Tags:                             toTagsXML(cluster.Tags),
		NodeType:                         cluster.NodeType,
		NumberOfNodes:                    cluster.NumberOfNodes,
		Encrypted:                        cluster.Encrypted,
		KmsKeyID:                         cluster.KmsKeyID,
		PubliclyAccessible:               cluster.PubliclyAccessible,
		AvailabilityZone:                 cluster.AvailabilityZone,
		VpcID:                            cluster.VpcID,
		ElasticIPStatus:                  toElasticIPStatusXML(cluster.ElasticIP),
		ClusterParameterGroups:           toClusterParameterGroupsXML(cluster.DBClusterParameterGroupName),
		ClusterNodes:                     toClusterNodesXML(cluster.NumberOfNodes),
		IamRoles:                         toIAMRolesXML(cluster.IAMRoles),
		DefaultIamRoleArn:                cluster.DefaultIAMRoleARN,
	}
}

// leaderPrivateIP / computePrivateIPBase build the deterministic private IPs
// synthesized for a cluster's node list.
const (
	leaderPrivateIP      = "10.0.0.1"
	computePrivateIPBase = 10
	nodeRoleLeader       = "LEADER"
	nodeRoleCompute      = "COMPUTE"
	nodeRoleShared       = "SHARED"
	parameterApplyInSync = "in-sync"
	singleNodeNodeCount  = 1
)

func toClusterParameterGroupsXML(name string) *clusterParameterGroupsXML {
	if name == "" {
		return nil
	}

	return &clusterParameterGroupsXML{
		ClusterParameterGroup: []clusterParameterGroupStatusXML{{
			ParameterGroupName:   name,
			ParameterApplyStatus: parameterApplyInSync,
		}},
	}
}

// toClusterNodesXML synthesizes the ClusterNodes list real Redshift returns.
// A single-node cluster reports exactly one node with role SHARED (it is both
// leader and compute); a multi-node cluster reports one LEADER plus
// numberOfNodes COMPUTE nodes. The count matters: terraform derives
// cluster_type from len(ClusterNodes) > 1, so emitting a leader+compute pair
// for a single-node cluster would make it read back as multi-node and drift.
func toClusterNodesXML(numberOfNodes int) *clusterNodesXML {
	if numberOfNodes <= 0 {
		return nil
	}

	if numberOfNodes == singleNodeNodeCount {
		return &clusterNodesXML{Member: []clusterNodeXML{
			{NodeRole: nodeRoleShared, PrivateIPAddress: leaderPrivateIP},
		}}
	}

	nodes := make([]clusterNodeXML, 0, numberOfNodes+1)
	nodes = append(nodes, clusterNodeXML{NodeRole: nodeRoleLeader, PrivateIPAddress: leaderPrivateIP})

	for i := 0; i < numberOfNodes; i++ {
		nodes = append(nodes, clusterNodeXML{
			NodeRole:         nodeRoleCompute,
			PrivateIPAddress: "10.0.0." + strconv.Itoa(computePrivateIPBase+i),
		})
	}

	return &clusterNodesXML{Member: nodes}
}

func toSnapshotXML(snap *rdbdriver.ClusterSnapshot) snapshotXML {
	return snapshotXML{
		SnapshotIdentifier:            snap.ID,
		SnapshotArn:                   snap.ARN,
		ClusterIdentifier:             snap.ClusterID,
		ClusterVersion:                snap.EngineVersion,
		Status:                        snap.State,
		SnapshotType:                  "manual",
		SnapshotCreateTime:            snap.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		NodeType:                      snap.NodeType,
		NumberOfNodes:                 snap.NumberOfNodes,
		Encrypted:                     snap.Encrypted,
		KmsKeyID:                      snap.KmsKeyID,
		TotalBackupSizeInMegaBytes:    snap.TotalBackupSizeInMegaBytes,
		ManualSnapshotRetentionPeriod: snap.ManualSnapshotRetentionPeriod,
		ManualSnapshotRemainingDays:   snap.ManualSnapshotRemainingDays,
		Tags:                          toTagsXML(snap.Tags),
	}
}

func toTagsXML(tags map[string]string) *tagsXML {
	if len(tags) == 0 {
		return nil
	}

	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	out := &tagsXML{Tag: make([]tagXML, 0, len(tags))}
	for _, k := range keys {
		out.Tag = append(out.Tag, tagXML{Key: k, Value: tags[k]})
	}

	return out
}

func toVpcSGsXML(sgs []string) *vpcSecurityGroupsXML {
	if len(sgs) == 0 {
		return nil
	}

	out := &vpcSecurityGroupsXML{
		VpcSecurityGroup: make([]vpcSecurityGroupXML, 0, len(sgs)),
	}
	for _, sg := range sgs {
		out.VpcSecurityGroup = append(out.VpcSecurityGroup, vpcSecurityGroupXML{
			VpcSecurityGroupID: sg,
			Status:             "active",
		})
	}

	return out
}

func toClusterSGsXML(sgs []string) *clusterSecurityGroupsXML {
	if len(sgs) == 0 {
		return nil
	}

	out := &clusterSecurityGroupsXML{
		ClusterSecurityGroup: make([]clusterSecurityGroupXML, 0, len(sgs)),
	}
	for _, sg := range sgs {
		out.ClusterSecurityGroup = append(out.ClusterSecurityGroup, clusterSecurityGroupXML{
			ClusterSecurityGroupName: sg,
			Status:                   "active",
		})
	}

	return out
}

func toElasticIPStatusXML(elasticIP string) *elasticIPStatusXML {
	if elasticIP == "" {
		return nil
	}

	return &elasticIPStatusXML{ElasticIP: elasticIP, Status: "attached"}
}

// formInt returns the integer value of a form field, or 0 on missing/parse error.
func formInt(v string) int {
	if v == "" {
		return 0
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		return 0
	}

	return n
}

// formBool returns the boolean value of a form field, or false on missing/parse error.
func formBool(v string) bool {
	if v == "" {
		return false
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		return false
	}

	return b
}
