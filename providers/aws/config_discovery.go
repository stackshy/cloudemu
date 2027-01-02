package aws

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/configservice"
	"github.com/stackshy/cloudemu/v2/providers/aws/keyspaces"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	configdriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// configInventory lists the account's resources as AWS Config configuration
// items. The resources come from the shared discovery engine; for the types
// Config rules look into, their configuration is read from the owning service.
type configInventory struct{ p *Provider }

// AWS Config resource types whose configuration is filled from the service.
const (
	cfgInstance      = "AWS::EC2::Instance"
	cfgVolume        = "AWS::EC2::Volume"
	cfgVPC           = "AWS::EC2::VPC"
	cfgSubnet        = "AWS::EC2::Subnet"
	cfgSecurityGroup = "AWS::EC2::SecurityGroup"
	cfgInterface     = "AWS::EC2::NetworkInterface"
	cfgEIP           = "AWS::EC2::EIP"
	cfgBucket        = "AWS::S3::Bucket"
	cfgTable         = "AWS::DynamoDB::Table"
	cfgFunction      = "AWS::Lambda::Function"
	cfgDBInstance    = "AWS::RDS::DBInstance"
	cfgDBCluster     = "AWS::RDS::DBCluster"
	cfgKey           = "AWS::KMS::Key"
	cfgTopic         = "AWS::SNS::Topic"
	cfgQueue         = "AWS::SQS::Queue"
	cfgUser          = "AWS::IAM::User"
	cfgRole          = "AWS::IAM::Role"
	cfgGroup         = "AWS::IAM::Group"
	cfgPolicy        = "AWS::IAM::Policy"
	cfgKeyspace      = "AWS::Cassandra::Keyspace"
	cfgSecret        = "AWS::SecretsManager::Secret" //nolint:gosec // a resource type, not a credential
)

// ec2StateTerminated is the state of an instance that no longer exists.
const ec2StateTerminated = "terminated"

// Property names the configuration documents share.
const (
	propName               = "name"
	propARN                = "arn"
	propState              = "state"
	propVpcID              = "vpcId"
	propSubnetID           = "subnetId"
	propInstanceID         = "instanceId"
	propCIDR               = "cidrBlock"
	propAZ                 = "availabilityZone"
	propKmsKeyID           = "kmsKeyId"
	propVolumeType         = "volumeType"
	propVolumeEncrypted    = "encrypted"
	propThroughput         = "throughput"
	propIOPS               = "iops"
	propEngine             = "engine"
	propGroupID            = "groupId"
	propFifoQueue          = "FifoQueue"
	propFifoTopic          = "FifoTopic"
	propQueueName          = "QueueName"
	propTopicName          = "TopicName"
	keyTypeHash            = "HASH"
	propGroupName          = "groupName"
	propPath               = "path"
	propStatus             = "status"
	propAttribute          = "attributeName"
	propRetention          = "backupRetentionPeriod"
	propCreateDate         = "createDate"
	propClusterID          = "dBClusterIdentifier"
	propDeletionProtection = "deletionProtection"
	propDescription        = "description"
	propLogBucket          = "destinationBucketName"
	propEnabled            = "enabled"
	propEngineVersion      = "engineVersion"
	propInterfaceID        = "networkInterfaceId"
	propPrivateIP          = "privateIpAddress"
	propRules              = "rules"
	propEncrypted          = "storageEncrypted"
	propTopicArn           = "TopicArn"
	propUserID             = "userId"
	propVolumeID           = "volumeId"
	propLogPrefix          = "logFilePrefix"
	propKeyType            = "keyType"
	keyTypeRange           = "RANGE"
)

// configType maps one discovery row type to its Config resource type.
type configType struct {
	name string
	// arnID is true for the types Config identifies by ARN instead of by name.
	arnID bool
	// home is the one region a global resource type is recorded in, if any.
	home string
}

// configTypes returns the Config resource type of every discovery row Config
// has a type for, keyed by service and type. Rows without an entry, such as SSM
// parameters and log groups, are not recorded by Config either.
func configTypes() map[string]configType {
	const (
		compute = resourcediscovery.ServiceCompute + "/"
		network = resourcediscovery.ServiceNetworking + "/"
		rds     = resourcediscovery.ServiceRelationalDB + "/"
		iam     = resourcediscovery.ServiceIAM + "/"
	)

	return map[string]configType{
		compute + resourcediscovery.TypeInstance:          {name: cfgInstance},
		compute + resourcediscovery.TypeVolume:            {name: cfgVolume},
		network + resourcediscovery.TypeVPC:               {name: cfgVPC},
		network + resourcediscovery.TypeSubnet:            {name: cfgSubnet},
		network + resourcediscovery.TypeSecurityGroup:     {name: cfgSecurityGroup},
		network + resourcediscovery.TypeNetworkIface:      {name: cfgInterface},
		network + resourcediscovery.TypeElasticIP:         {name: cfgEIP},
		network + resourcediscovery.TypeNATGateway:        {name: "AWS::EC2::NatGateway"},
		network + resourcediscovery.TypeInternetGateway:   {name: "AWS::EC2::InternetGateway"},
		network + resourcediscovery.TypePeeringConnection: {name: "AWS::EC2::VPCPeeringConnection"},
		network + resourcediscovery.TypeRouteTable:        {name: "AWS::EC2::RouteTable"},
		rds + resourcediscovery.TypeDBInstance:            {name: cfgDBInstance},
		rds + resourcediscovery.TypeDBCluster:             {name: cfgDBCluster},
		rds + resourcediscovery.TypeDBSnapshot:            {name: "AWS::RDS::DBSnapshot"},
		iam + resourcediscovery.TypeUser:                  {name: cfgUser},
		iam + resourcediscovery.TypeRole:                  {name: cfgRole},
		iam + resourcediscovery.TypeGroup:                 {name: cfgGroup},
		iam + resourcediscovery.TypePolicy:                {name: cfgPolicy},

		resourcediscovery.ServiceStorage + "/" + resourcediscovery.TypeBucket:       {name: cfgBucket},
		resourcediscovery.ServiceDatabase + "/" + resourcediscovery.TypeTable:       {name: cfgTable},
		resourcediscovery.ServiceServerless + "/" + resourcediscovery.TypeFunction:  {name: cfgFunction},
		resourcediscovery.ServiceKubernetes + "/" + resourcediscovery.TypeCluster:   {name: "AWS::EKS::Cluster"},
		resourcediscovery.ServiceRedshift + "/" + resourcediscovery.TypeCluster:     {name: "AWS::Redshift::Cluster"},
		resourcediscovery.ServiceSecrets + "/" + resourcediscovery.TypeSecret:       {name: cfgSecret, arnID: true},
		resourcediscovery.ServiceContainer + "/" + resourcediscovery.TypeRepository: {name: "AWS::ECR::Repository"},
		resourcediscovery.ServiceQueue + "/" + resourcediscovery.TypeQueue:          {name: cfgQueue},
		resourcediscovery.ServiceNotif + "/" + resourcediscovery.TypeTopic:          {name: cfgTopic, arnID: true},
		resourcediscovery.ServiceDNS + "/" + resourcediscovery.TypeZone:             {name: "AWS::Route53::HostedZone", home: "us-east-1"},
		resourcediscovery.ServiceLB + "/" + resourcediscovery.TypeLoadBalancer: {
			name: "AWS::ElasticLoadBalancingV2::LoadBalancer", arnID: true,
		},
		resourcediscovery.ServiceMonitoring + "/" + resourcediscovery.TypeAlarm: {name: "AWS::CloudWatch::Alarm"},

		"ecs/cluster":                       {name: "AWS::ECS::Cluster", arnID: true},
		"glue/job":                          {name: "AWS::Glue::Job"},
		"kafka/cluster":                     {name: "AWS::MSK::Cluster", arnID: true},
		"es/domain":                         {name: "AWS::OpenSearch::Domain"},
		"states/stateMachine":               {name: "AWS::StepFunctions::StateMachine", arnID: true},
		"kms/key":                           {name: cfgKey},
		"kinesis/stream":                    {name: "AWS::Kinesis::Stream"},
		"guardduty/detector":                {name: "AWS::GuardDuty::Detector"},
		"cloudtrail/trail":                  {name: "AWS::CloudTrail::Trail"},
		"wafv2/webacl":                      {name: "AWS::WAFv2::WebACL", arnID: true},
		"network-firewall/firewall":         {name: "AWS::NetworkFirewall::Firewall", arnID: true},
		"network-firewall/firewall-policy":  {name: "AWS::NetworkFirewall::FirewallPolicy", arnID: true},
		"network-firewall/rule-group":       {name: "AWS::NetworkFirewall::RuleGroup", arnID: true},
		"cassandra/keyspace":                {name: cfgKeyspace},
		"route53resolver/resolver-endpoint": {name: "AWS::Route53Resolver::ResolverEndpoint"},
		"events/event-bus":                  {name: "AWS::Events::EventBus"},
		"acm/certificate":                   {name: "AWS::ACM::Certificate", arnID: true},
		"codeartifact/domain":               {name: "AWS::CodeArtifact::Domain"},
		"codeartifact/repository":           {name: "AWS::CodeArtifact::Repository", arnID: true},
	}
}

// configDetail is what the owning service says about one resource.
type configDetail struct {
	id      string // the id Config uses, when it is not the row's
	name    string
	az      string
	created time.Time
	config  map[string]any
	extra   map[string]any // supplementaryConfiguration
}

// configDetails holds the details of the resources of one Config type, by the
// row's id or ARN.
type configDetails map[string]map[string]configDetail

func (d configDetails) add(typ, key string, detail *configDetail) {
	if d[typ] == nil {
		d[typ] = map[string]configDetail{}
	}

	d[typ][key] = *detail
}

// list returns every recordable resource of the provider's account and region.
func (c configInventory) list(ctx context.Context) ([]configdriver.ConfigurationItem, error) {
	// Some services scope their listings by the region of the request.
	ctx = scope.WithRegion(ctx, c.p.Region)

	rows, err := c.p.ResourceDiscovery.Raw().ListAll(ctx)
	if err != nil {
		return nil, err
	}

	details, err := c.details(ctx)
	if err != nil {
		return nil, err
	}

	types := configTypes()
	out := make([]configdriver.ConfigurationItem, 0, len(rows))

	for i := range rows {
		t, ok := types[rows[i].Service+"/"+rows[i].Type]
		if !ok || !c.recordedHere(&t, rows[i].Region) || builtIn(&t, rows[i].ID) {
			continue
		}

		detail, ok := findDetail(details, t.name, &rows[i])
		if !ok {
			continue
		}

		item, err := configItem(&t, &rows[i], &detail)
		if err != nil {
			return nil, err
		}

		out = append(out, item)
	}

	return out, nil
}

// builtIn reports the resources AWS puts in every account, which are not the
// account's own.
func builtIn(t *configType, id string) bool {
	return t.name == cfgKeyspace && keyspaces.IsSystemKeyspace(id)
}

// withoutGlobalIAM reports the Regions where Config does not record IAM users,
// groups, roles and policies: those it has supported only since February 2022.
func withoutGlobalIAM(region string) bool {
	switch region {
	case "ap-east-2", "ap-south-2", "ap-southeast-4", "ap-southeast-5", "ap-southeast-6", "ap-southeast-7", "ca-west-1",
		"eu-central-2", "eu-south-2", "il-central-1", "me-central-1", "mx-central-1":
		return true
	default:
		return false
	}
}

// recordedHere reports whether this region's recorder sees the resource: S3
// buckets are recorded where they live, and some global types in one region or
// not in every one.
func (c configInventory) recordedHere(t *configType, region string) bool {
	if t.home != "" {
		return c.p.Region == t.home
	}

	switch t.name {
	case cfgUser, cfgRole, cfgGroup, cfgPolicy:
		if withoutGlobalIAM(c.p.Region) {
			return false
		}
	}

	return region == "" || region == c.p.Region
}

// detailedTypes are the types that always have a detail. A row without one was
// created or deleted while the inventory was read, or is not recorded at all.
func detailedTypes() map[string]bool {
	return map[string]bool{
		cfgInstance: true, cfgVolume: true, cfgVPC: true, cfgSubnet: true, cfgSecurityGroup: true, cfgInterface: true,
		cfgEIP: true, cfgBucket: true, cfgTable: true, cfgFunction: true, cfgDBInstance: true, cfgDBCluster: true,
		cfgKey: true, cfgTopic: true, cfgQueue: true, cfgUser: true, cfgRole: true, cfgGroup: true, cfgPolicy: true,
	}
}

func findDetail(details configDetails, typ string, row *resourcediscovery.Resource) (configDetail, bool) {
	if d, ok := details[typ][row.ARN]; ok {
		return d, true
	}

	if d, ok := details[typ][row.ID]; ok {
		return d, true
	}

	return configDetail{}, !detailedTypes()[typ]
}

func configItem(
	t *configType, row *resourcediscovery.Resource, d *configDetail,
) (configdriver.ConfigurationItem, error) {
	item := configdriver.ConfigurationItem{
		ResourceType: t.name, ResourceID: row.ID, ResourceName: d.name, Arn: row.ARN,
		Tags: row.Tags, AvailabilityZone: d.az, ResourceCreated: d.created,
	}

	// Named resources carry their name; EC2 ones only have an id.
	if item.ResourceName == "" && !strings.HasPrefix(t.name, "AWS::EC2::") {
		item.ResourceName = row.ID
	}

	switch {
	case d.id != "":
		item.ResourceID = d.id
	case t.arnID && row.ARN != "":
		item.ResourceID = row.ARN
	}

	config := d.config
	if config == nil {
		config = map[string]any{propName: row.ID, propARN: row.ARN}
		if row.State != "" {
			config[propState] = row.State
		}
	}

	doc, err := json.Marshal(config)
	if err != nil {
		return item, err
	}

	item.Configuration = string(doc)
	item.SupplementaryConfig, err = jsonValues(d.extra)

	return item, err
}

func jsonValues(in map[string]any) (map[string]string, error) {
	out := make(map[string]string, len(in))

	for k, v := range in {
		doc, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}

		out[k] = string(doc)
	}

	return out, nil
}

// details reads the configuration of every detailed type.
func (c configInventory) details(ctx context.Context) (configDetails, error) {
	out := configDetails{}

	for _, read := range []func(context.Context, configDetails) error{
		c.instances, c.volumes, c.networks, c.securityGroups, c.addresses, c.buckets, c.tables, c.functions,
		c.databases, c.keys, c.topics, c.queues, c.principals, c.policies,
	} {
		if err := read(ctx, out); err != nil {
			return nil, err
		}
	}

	return out, nil
}

// createdAt parses the creation time a service reports as text.
func createdAt(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}

	return t.UTC()
}

func (c configInventory) instances(ctx context.Context, out configDetails) error {
	list, err := c.p.EC2.Mock.DescribeInstances(ctx, nil, nil, computedriver.DescribeInstancesOptions{IncludeManagedResources: true})
	if err != nil {
		return err
	}

	addrs, err := c.p.VPC.Mock.DescribeAddresses(ctx, nil)
	if err != nil {
		return err
	}

	public := make(map[string]string, len(addrs))
	for i := range addrs {
		public[addrs[i].InstanceID] = addrs[i].PublicIP
	}

	for i := range list {
		in := &list[i]
		// EC2 lists a terminated instance for a while; to Config it is deleted.
		if in.State == ec2StateTerminated {
			continue
		}

		if in.PublicIP == "" {
			in.PublicIP = public[in.ID]
		}

		out.add(cfgInstance, in.ID, &configDetail{
			az: firstZone(in.Zones), created: createdAt(in.LaunchTime), config: instanceConfiguration(in),
		})
	}

	return nil
}

func firstZone(zones []string) string {
	if len(zones) == 0 {
		return ""
	}

	return zones[0]
}

func instanceConfiguration(in *computedriver.Instance) map[string]any {
	groups := make([]map[string]any, 0, len(in.SecurityGroups))
	for _, id := range in.SecurityGroups {
		groups = append(groups, map[string]any{propGroupID: id})
	}

	// A launch that sets no metadata options gets IMDSv1 and v2.
	tokens, endpoint := in.MetadataOptions.HTTPTokens, in.MetadataOptions.HTTPEndpoint
	if tokens == "" {
		tokens = "optional"
	}

	if endpoint == "" {
		endpoint = propEnabled
	}

	cfg := map[string]any{
		propInstanceID: in.ID, "imageId": in.ImageID, "instanceType": in.InstanceType, "launchTime": in.LaunchTime,
		propState: map[string]any{propName: in.State}, propPrivateIP: in.PrivateIP, propSubnetID: in.SubnetID,
		propVpcID: in.VPCID, "securityGroups": groups, "placement": map[string]any{propAZ: firstZone(in.Zones)},
		"metadataOptions": map[string]any{"httpTokens": tokens, "httpEndpoint": endpoint},
	}

	if in.PublicIP != "" {
		cfg["publicIpAddress"] = in.PublicIP
	}

	if in.KeyName != "" {
		cfg["keyName"] = in.KeyName
	}

	return cfg
}

func (c configInventory) volumes(ctx context.Context, out configDetails) error {
	list, err := c.p.EC2.Mock.DescribeVolumes(ctx, nil)
	if err != nil {
		return err
	}

	for i := range list {
		v := &list[i]
		attachments := []map[string]any{}

		if v.AttachedTo != "" {
			attachments = append(attachments, map[string]any{
				propInstanceID: v.AttachedTo, "device": v.Device, propVolumeID: v.ID, propState: "attached",
				"deleteOnTermination": v.DeleteOnTermination,
			})
		}

		out.add(cfgVolume, v.ID, &configDetail{
			az: v.AvailabilityZone, created: createdAt(v.CreatedAt),
			config: map[string]any{
				propVolumeID: v.ID, "size": v.Size, propVolumeType: v.VolumeType, propState: v.State, propAZ: v.AvailabilityZone,
				propVolumeEncrypted: v.Encrypted, propKmsKeyID: v.KmsKeyID, "snapshotId": v.SnapshotID, propIOPS: v.IOPS,
				propThroughput: v.Throughput, "attachments": attachments,
			},
		})
	}

	return nil
}

func (c configInventory) networks(ctx context.Context, out configDetails) error {
	vpcs, err := c.p.VPC.Mock.DescribeVPCs(ctx, nil)
	if err != nil {
		return err
	}

	for i := range vpcs {
		v := &vpcs[i]
		out.add(cfgVPC, v.ID, &configDetail{config: map[string]any{
			propVpcID: v.ID, propCIDR: v.CIDRBlock, propState: v.State, "isDefault": v.IsDefault,
			"instanceTenancy": v.InstanceTenancy, "dhcpOptionsId": v.DhcpOptionsID,
		}})
	}

	subnets, err := c.p.VPC.Mock.DescribeSubnets(ctx, nil)
	if err != nil {
		return err
	}

	for i := range subnets {
		s := &subnets[i]
		out.add(cfgSubnet, s.ID, &configDetail{az: s.AvailabilityZone, config: map[string]any{
			propSubnetID: s.ID, propVpcID: s.VPCID, propCIDR: s.CIDRBlock, propState: s.State, propAZ: s.AvailabilityZone,
			"mapPublicIpOnLaunch": s.MapPublicIPOnLaunch, "defaultForAz": s.IsDefault,
		}})
	}

	ifaces, err := c.p.VPC.Mock.DescribeNetworkInterfaces(ctx, nil)
	if err != nil {
		return err
	}

	for i := range ifaces {
		n := &ifaces[i]
		out.add(cfgInterface, n.ID, &configDetail{config: map[string]any{
			propInterfaceID: n.ID, propVpcID: n.VPCID, propSubnetID: n.SubnetID, propStatus: n.Status,
			propPrivateIP: n.PrivateIP, "macAddress": n.MacAddress, "sourceDestCheck": n.SourceDestCheck,
			"attachment": map[string]any{"attachmentId": n.AttachmentID, propInstanceID: n.InstanceID, "deviceIndex": n.DeviceIndex},
		}})
	}

	return nil
}

func (c configInventory) securityGroups(ctx context.Context, out configDetails) error {
	list, err := c.p.VPC.Mock.DescribeSecurityGroups(ctx, nil)
	if err != nil {
		return err
	}

	for i := range list {
		g := &list[i]
		out.add(cfgSecurityGroup, g.ID, &configDetail{name: g.Name, config: map[string]any{
			propGroupID: g.ID, propGroupName: g.Name, propDescription: g.Description, propVpcID: g.VPCID,
			"ownerId":       c.p.AccountID,
			"ipPermissions": permissions(g.IngressRules), "ipPermissionsEgress": permissions(g.EgressRules),
		}})
	}

	return nil
}

// permissions renders security group rules, one permission per rule.
func permissions(rules []netdriver.SecurityRule) []map[string]any {
	out := make([]map[string]any, 0, len(rules))

	for i := range rules {
		r := &rules[i]
		p := map[string]any{
			"ipProtocol": r.Protocol, "ipv4Ranges": []any{}, "ipv6Ranges": []any{}, "prefixListIds": []any{},
			"userIdGroupPairs": []any{},
		}

		// A rule for all protocols has no ports.
		if r.Protocol != "-1" {
			p["fromPort"], p["toPort"] = r.FromPort, r.ToPort
		}

		switch {
		case r.CIDR != "":
			p["ipv4Ranges"] = []any{map[string]any{"cidrIp": r.CIDR}}
		case r.IPv6CIDR != "":
			p["ipv6Ranges"] = []any{map[string]any{"cidrIpv6": r.IPv6CIDR}}
		case r.PrefixListID != "":
			p["prefixListIds"] = []any{map[string]any{"prefixListId": r.PrefixListID}}
		case r.ReferencedGroupID != "":
			p["userIdGroupPairs"] = []any{map[string]any{propGroupID: r.ReferencedGroupID, propUserID: r.ReferencedGroupOwnerID}}
		}

		out = append(out, p)
	}

	return out
}

func (c configInventory) addresses(ctx context.Context, out configDetails) error {
	list, err := c.p.VPC.Mock.DescribeAddresses(ctx, nil)
	if err != nil {
		return err
	}

	for i := range list {
		a := &list[i]
		out.add(cfgEIP, a.AllocationID, &configDetail{name: a.PublicIP, config: map[string]any{
			"allocationId": a.AllocationID, "publicIp": a.PublicIP, "associationId": a.AssociationID, "domain": "vpc",
			propInstanceID: a.InstanceID, propInterfaceID: a.NetworkInterfaceID, propPrivateIP: a.PrivateIP,
		}})
	}

	return nil
}

func (c configInventory) buckets(ctx context.Context, out configDetails) error {
	list, err := c.p.S3.Mock.ListBuckets(ctx)
	if err != nil {
		return err
	}

	for i := range list {
		b := &list[i]

		status, err := c.p.S3.Mock.VersioningStatus(ctx, b.Name)
		if cerrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return err
		}

		if status == "" {
			status = "Off"
		}

		extra := map[string]any{
			"BucketVersioningConfiguration":     map[string]any{propStatus: status, "isMfaDeleteEnabled": nil},
			"ServerSideEncryptionConfiguration": c.bucketEncryption(ctx, b.Name),
			"PublicAccessBlockConfiguration":    c.publicAccessBlock(ctx, b.Name),
			"BucketLoggingConfiguration":        c.bucketLogging(ctx, b.Name),
		}

		out.add(cfgBucket, b.Name, &configDetail{
			created: createdAt(b.CreatedAt), extra: extra,
			config: map[string]any{propName: b.Name, "region": b.Region, "creationDate": b.CreatedAt},
		})
	}

	return nil
}

// bucketDocument reads one stored bucket configuration into v. It reports false
// when the bucket has none.
func (c configInventory) bucketDocument(ctx context.Context, bucket, name string, v any) bool {
	doc, err := c.p.S3.Mock.GetBucketConfig(ctx, bucket, name)

	return err == nil && xml.Unmarshal(doc, v) == nil
}

func (c configInventory) bucketEncryption(ctx context.Context, bucket string) any {
	var doc struct {
		Rules []struct {
			Algorithm string `xml:"ApplyServerSideEncryptionByDefault>SSEAlgorithm"`
			KeyID     string `xml:"ApplyServerSideEncryptionByDefault>KMSMasterKeyID"`
			BucketKey bool   `xml:"BucketKeyEnabled"`
		} `xml:"Rule"`
	}

	rule := func(algorithm, keyID string, bucketKey bool) map[string]any {
		return map[string]any{
			"applyServerSideEncryptionByDefault": map[string]any{"sseAlgorithm": algorithm, "kmsMasterKeyID": keyID},
			"bucketKeyEnabled":                   bucketKey,
		}
	}

	// Every bucket has SSE-S3 default encryption unless it sets its own.
	if !c.bucketDocument(ctx, bucket, "encryption", &doc) || len(doc.Rules) == 0 {
		return map[string]any{propRules: []any{rule("AES256", "", false)}}
	}

	rules := make([]any, 0, len(doc.Rules))
	for _, r := range doc.Rules {
		rules = append(rules, rule(r.Algorithm, r.KeyID, r.BucketKey))
	}

	return map[string]any{propRules: rules}
}

func (c configInventory) publicAccessBlock(ctx context.Context, bucket string) any {
	var doc struct {
		BlockPublicAcls       bool `xml:"BlockPublicAcls" json:"blockPublicAcls"`
		IgnorePublicAcls      bool `xml:"IgnorePublicAcls" json:"ignorePublicAcls"`
		BlockPublicPolicy     bool `xml:"BlockPublicPolicy" json:"blockPublicPolicy"`
		RestrictPublicBuckets bool `xml:"RestrictPublicBuckets" json:"restrictPublicBuckets"`
	}

	if !c.bucketDocument(ctx, bucket, "publicAccessBlock", &doc) {
		return nil
	}

	return doc
}

func (c configInventory) bucketLogging(ctx context.Context, bucket string) any {
	var doc struct {
		Bucket string `xml:"LoggingEnabled>TargetBucket"`
		Prefix string `xml:"LoggingEnabled>TargetPrefix"`
	}

	if !c.bucketDocument(ctx, bucket, "logging", &doc) || doc.Bucket == "" {
		return map[string]any{propLogBucket: nil, propLogPrefix: nil}
	}

	return map[string]any{propLogBucket: doc.Bucket, propLogPrefix: doc.Prefix}
}

func (c configInventory) tables(ctx context.Context, out configDetails) error {
	names, err := c.p.DynamoDB.Mock.ListTables(ctx)
	if err != nil {
		return err
	}

	for _, name := range names {
		t, err := c.p.DynamoDB.Mock.DescribeTable(ctx, name)
		if cerrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return err
		}

		pitr, err := c.p.DynamoDB.Mock.GetPITR(ctx, name)
		if cerrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return err
		}

		status := "DISABLED"
		if pitr {
			status = "ENABLED"
		}

		schema := []map[string]any{{propAttribute: t.PartitionKey, propKeyType: keyTypeHash}}
		if t.SortKey != "" {
			schema = append(schema, map[string]any{propAttribute: t.SortKey, propKeyType: keyTypeRange})
		}

		out.add(cfgTable, name, &configDetail{
			created: time.Unix(int64(t.CreatedAtUnix), 0).UTC(),
			config: map[string]any{
				"tableName": name, "tableArn": t.TableArn, "tableId": t.TableID, "keySchema": schema,
				"billingModeSummary": map[string]any{"billingMode": t.BillingMode},
				"provisionedThroughput": map[string]any{
					"readCapacityUnits": t.ReadCapacityUnits, "writeCapacityUnits": t.WriteCapacityUnits,
				},
				"deletionProtectionEnabled": t.DeletionProtectionEnabled,
			},
			extra: map[string]any{"ContinuousBackupsDescription": map[string]any{
				"pointInTimeRecoveryDescription": map[string]any{"pointInTimeRecoveryStatus": status},
			}},
		})
	}

	return nil
}

func (c configInventory) functions(ctx context.Context, out configDetails) error {
	list, err := c.p.Lambda.Mock.ListFunctions(ctx)
	if err != nil {
		return err
	}

	for i := range list {
		f := &list[i]

		aws, err := c.p.Lambda.Mock.GetFunctionAWSConfig(ctx, f.Name)
		if cerrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return err
		}

		cfg := map[string]any{
			"functionName": f.Name, "functionArn": f.ARN, "runtime": f.Runtime, "handler": f.Handler, "role": f.Role,
			propDescription: f.Description, "memorySize": f.Memory, "timeout": f.Timeout, "codeSha256": f.CodeSHA256,
			"codeSize": f.CodeSize, "version": f.Version, "vpcConfig": nil, "deadLetterConfig": nil,
		}

		if v := aws.VPCConfig; v != nil {
			cfg["vpcConfig"] = map[string]any{propSubnetID + "s": v.SubnetIDs, "securityGroupIds": v.SecurityGroupIDs}
		}

		if d := aws.DeadLetterConfig; d != nil {
			cfg["deadLetterConfig"] = map[string]any{"targetArn": d.TargetArn}
		}

		out.add(cfgFunction, f.Name, &configDetail{config: cfg})
	}

	return nil
}

func (c configInventory) databases(ctx context.Context, out configDetails) error {
	list, err := c.p.RDS.Mock.DescribeInstances(ctx, nil)
	if err != nil {
		return err
	}

	for i := range list {
		d := &list[i]
		// Config identifies an instance by its immutable resource id.
		out.add(cfgDBInstance, d.ARN, &configDetail{
			id: d.DbiResourceID, name: d.ID, az: d.AvailabilityZone, created: d.CreatedAt.UTC(),
			config: map[string]any{
				"dBInstanceIdentifier": d.ID, "dBInstanceArn": d.ARN, "dbiResourceId": d.DbiResourceID,
				"dBInstanceClass": d.InstanceClass, "dBInstanceStatus": d.State, propEngine: d.Engine,
				propEngineVersion: d.EngineVersion, "allocatedStorage": d.AllocatedStorage, "storageType": d.StorageType,
				propEncrypted: d.StorageEncrypted, propKmsKeyID: d.KmsKeyID, "publiclyAccessible": d.PubliclyAccessible,
				"multiAZ": d.MultiAZ, propRetention: d.BackupRetentionPeriod,
				"preferredBackupWindow": d.PreferredBackupWindow, propDeletionProtection: d.DeletionProtection,
				propClusterID: d.ClusterID, "readReplicaSourceDBInstanceIdentifier": d.ReadReplicaSource,
				propAZ: d.AvailabilityZone,
			},
		})
	}

	clusters, err := c.p.RDS.Mock.DescribeClusters(ctx, nil)
	if err != nil {
		return err
	}

	for i := range clusters {
		d := &clusters[i]
		out.add(cfgDBCluster, d.ARN, &configDetail{
			id: d.DBClusterResourceID, name: d.ID, created: d.CreatedAt.UTC(),
			config: map[string]any{
				propClusterID: d.ID, "dBClusterArn": d.ARN, "dbClusterResourceId": d.DBClusterResourceID,
				propStatus: d.State, propEngine: d.Engine, propEngineVersion: d.EngineVersion,
				propEncrypted: d.StorageEncrypted, propKmsKeyID: d.KmsKeyID,
				propRetention: d.BackupRetentionPeriod, propDeletionProtection: d.DeletionProtection,
			},
		})
	}

	return nil
}

func (c configInventory) keys(ctx context.Context, out configDetails) error {
	list, err := c.p.KMS.Mock.ListKeys(ctx)
	if err != nil {
		return err
	}

	for i := range list {
		k := &list[i]
		cfg := map[string]any{
			"keyId": k.KeyID, propARN: k.ARN, propDescription: k.Description, propEnabled: k.Enabled, "keyUsage": k.KeyUsage,
			"keyState": k.KeyState, "keySpec": k.KeySpec, "origin": k.Origin, "keyManager": k.KeyManager,
			"multiRegion": k.MultiRegion, "customKeyStoreId": k.CustomKeyStoreID,
		}

		out.add(cfgKey, k.KeyID, &configDetail{
			created: k.CreationDate.UTC(), config: cfg,
			extra: map[string]any{"KeyRotationStatus": map[string]any{"keyRotationEnabled": c.keyRotates(ctx, k)}},
		})
	}

	return nil
}

// keyRotates reports whether automatic rotation is on. Keys that do not support
// rotation reject the call, which is the same as off.
func (c configInventory) keyRotates(ctx context.Context, k *kmsdriver.KeyMetadata) bool {
	status, err := c.p.KMS.Mock.GetKeyRotationStatus(ctx, k.KeyID)

	return err == nil && status.Enabled
}

func (c configInventory) topics(ctx context.Context, out configDetails) error {
	list, err := c.p.SNS.Mock.ListTopics(ctx, scope.Scope{})
	if err != nil {
		return err
	}

	for i := range list {
		t := &list[i]
		out.add(cfgTopic, t.Name, &configDetail{config: map[string]any{
			propTopicArn: t.ResourceID, "Owner": c.p.AccountID, "DisplayName": t.DisplayName,
			"KmsMasterKeyId": t.KmsMasterKeyID, propFifoTopic: t.FifoTopic,
		}})
	}

	return nil
}

func (c configInventory) queues(ctx context.Context, out configDetails) error {
	list, err := c.p.SQS.Mock.ListQueues(ctx, "")
	if err != nil {
		return err
	}

	for i := range list {
		q := &list[i]
		out.add(cfgQueue, q.Name, &configDetail{id: q.URL, config: map[string]any{
			"QueueArn": q.ARN, propFifoQueue: q.FIFO,
		}})
	}

	return nil
}

// principals reads IAM users, roles and groups. Config identifies them by their
// unique id, so one re-created under the same name is a new resource.
func (c configInventory) principals(ctx context.Context, out configDetails) error {
	users, err := c.p.IAM.Mock.ListUsers(ctx)
	if err != nil {
		return err
	}

	for i := range users {
		u := &users[i]
		out.add(cfgUser, u.ARN, &configDetail{id: u.ID, name: u.Name, created: createdAt(u.CreatedAt), config: map[string]any{
			propUserID: u.ID, "userName": u.Name, propARN: u.ARN, propPath: u.Path, propCreateDate: u.CreatedAt,
		}})
	}

	roles, err := c.p.IAM.Mock.ListRoles(ctx)
	if err != nil {
		return err
	}

	for i := range roles {
		r := &roles[i]
		out.add(cfgRole, r.ARN, &configDetail{id: r.ID, name: r.Name, created: createdAt(r.CreatedAt), config: map[string]any{
			"roleId": r.ID, "roleName": r.Name, propARN: r.ARN, propPath: r.Path, propCreateDate: r.CreatedAt,
			"assumeRolePolicyDocument": r.AssumeRolePolicyDoc,
		}})
	}

	groups, err := c.p.IAM.Mock.ListGroups(ctx)
	if err != nil {
		return err
	}

	for i := range groups {
		g := &groups[i]
		out.add(cfgGroup, g.ARN, &configDetail{id: g.ID, name: g.Name, created: createdAt(g.CreatedAt), config: map[string]any{
			"groupId": g.ID, propGroupName: g.Name, propARN: g.ARN, propPath: g.Path, propCreateDate: g.CreatedAt,
		}})
	}

	return nil
}

// policies reads the customer-managed policies; Config does not record the
// AWS-managed ones.
func (c configInventory) policies(ctx context.Context, out configDetails) error {
	list, err := c.p.IAM.Mock.ListPolicies(ctx)
	if err != nil {
		return err
	}

	for i := range list {
		p := &list[i]
		if strings.HasPrefix(p.ARN, "arn:aws:iam::aws:") {
			continue
		}

		out.add(cfgPolicy, p.ARN, &configDetail{id: p.ID, name: p.Name, config: map[string]any{
			"policyId": p.ID, "policyName": p.Name, propARN: p.ARN, propPath: p.Path, propDescription: p.Description,
			"document": p.PolicyDocument,
		}})
	}

	return nil
}

// configTemplateFetcher reads a conformance pack template from the emulated S3.
func configTemplateFetcher(p *Provider) configservice.TemplateFetcher {
	return func(ctx context.Context, bucket, key string) ([]byte, error) {
		obj, err := p.S3.Mock.GetObject(ctx, bucket, key)
		if err != nil {
			return nil, err
		}

		return obj.Data, nil
	}
}
