// Package aws provides AWS mock provider factories.
package aws

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/aws/acm"
	"github.com/stackshy/cloudemu/v2/providers/aws/aoss"
	"github.com/stackshy/cloudemu/v2/providers/aws/apigateway"
	"github.com/stackshy/cloudemu/v2/providers/aws/apigatewayv2"
	"github.com/stackshy/cloudemu/v2/providers/aws/appflow"
	"github.com/stackshy/cloudemu/v2/providers/aws/apprunner"
	"github.com/stackshy/cloudemu/v2/providers/aws/appsync"
	"github.com/stackshy/cloudemu/v2/providers/aws/aps"
	"github.com/stackshy/cloudemu/v2/providers/aws/athena"
	"github.com/stackshy/cloudemu/v2/providers/aws/backup"
	"github.com/stackshy/cloudemu/v2/providers/aws/batch"
	"github.com/stackshy/cloudemu/v2/providers/aws/bedrock"
	"github.com/stackshy/cloudemu/v2/providers/aws/bedrockagent"
	"github.com/stackshy/cloudemu/v2/providers/aws/bedrockagentruntime"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudformation"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudfront"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudtrail"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudwatchlogs"
	"github.com/stackshy/cloudemu/v2/providers/aws/codeartifact"
	"github.com/stackshy/cloudemu/v2/providers/aws/cognito"
	"github.com/stackshy/cloudemu/v2/providers/aws/configservice"
	"github.com/stackshy/cloudemu/v2/providers/aws/dynamodb"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	"github.com/stackshy/cloudemu/v2/providers/aws/ecr"
	"github.com/stackshy/cloudemu/v2/providers/aws/ecs"
	"github.com/stackshy/cloudemu/v2/providers/aws/efs"
	"github.com/stackshy/cloudemu/v2/providers/aws/eks"
	"github.com/stackshy/cloudemu/v2/providers/aws/elasticache"
	"github.com/stackshy/cloudemu/v2/providers/aws/elbv2"
	"github.com/stackshy/cloudemu/v2/providers/aws/emr"
	"github.com/stackshy/cloudemu/v2/providers/aws/eventbridge"
	"github.com/stackshy/cloudemu/v2/providers/aws/eventbridgescheduler"
	"github.com/stackshy/cloudemu/v2/providers/aws/fis"
	"github.com/stackshy/cloudemu/v2/providers/aws/globalaccelerator"
	"github.com/stackshy/cloudemu/v2/providers/aws/glue"
	"github.com/stackshy/cloudemu/v2/providers/aws/grafana"
	"github.com/stackshy/cloudemu/v2/providers/aws/guardduty"
	"github.com/stackshy/cloudemu/v2/providers/aws/healthlake"
	"github.com/stackshy/cloudemu/v2/providers/aws/iam"
	"github.com/stackshy/cloudemu/v2/providers/aws/kafka"
	"github.com/stackshy/cloudemu/v2/providers/aws/kendra"
	"github.com/stackshy/cloudemu/v2/providers/aws/keyspaces"
	"github.com/stackshy/cloudemu/v2/providers/aws/kinesis"
	"github.com/stackshy/cloudemu/v2/providers/aws/kinesisvideo"
	"github.com/stackshy/cloudemu/v2/providers/aws/kms"
	"github.com/stackshy/cloudemu/v2/providers/aws/kmscrypto"
	"github.com/stackshy/cloudemu/v2/providers/aws/lambda"
	"github.com/stackshy/cloudemu/v2/providers/aws/location"
	"github.com/stackshy/cloudemu/v2/providers/aws/memorydb"
	"github.com/stackshy/cloudemu/v2/providers/aws/mq"
	"github.com/stackshy/cloudemu/v2/providers/aws/mwaa"
	"github.com/stackshy/cloudemu/v2/providers/aws/networkfirewall"
	"github.com/stackshy/cloudemu/v2/providers/aws/opensearch"
	"github.com/stackshy/cloudemu/v2/providers/aws/rds"
	"github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/providers/aws/resourceexplorer2"
	"github.com/stackshy/cloudemu/v2/providers/aws/route53"
	"github.com/stackshy/cloudemu/v2/providers/aws/route53resolver"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/providers/aws/sagemaker"
	"github.com/stackshy/cloudemu/v2/providers/aws/savingsplans"
	"github.com/stackshy/cloudemu/v2/providers/aws/secretsmanager"
	"github.com/stackshy/cloudemu/v2/providers/aws/servicequotas"
	"github.com/stackshy/cloudemu/v2/providers/aws/sesv2"
	"github.com/stackshy/cloudemu/v2/providers/aws/sfn"
	"github.com/stackshy/cloudemu/v2/providers/aws/sns"
	"github.com/stackshy/cloudemu/v2/providers/aws/sqs"
	"github.com/stackshy/cloudemu/v2/providers/aws/ssm"
	"github.com/stackshy/cloudemu/v2/providers/aws/sts"
	"github.com/stackshy/cloudemu/v2/providers/aws/timestreamwrite"
	"github.com/stackshy/cloudemu/v2/providers/aws/transfer"
	"github.com/stackshy/cloudemu/v2/providers/aws/vpc"
	"github.com/stackshy/cloudemu/v2/providers/aws/vpclattice"
	"github.com/stackshy/cloudemu/v2/providers/aws/wafv2"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	eksdriver "github.com/stackshy/cloudemu/v2/services/eks/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// eksClusters is the slice of the EKS mock that discovery reads. It's typed as
// an interface so the vanished-cluster (NotFound) skip can be tested with a
// fake.
type eksClusters interface {
	ListClusters(ctx context.Context) ([]string, error)
	DescribeCluster(ctx context.Context, name string) (*eksdriver.Cluster, error)
	ListNodegroups(ctx context.Context, clusterName string) ([]string, error)
}

// ipamMetrics adapts the IPAM metrics of the VPC mock to a CloudWatch metric
// source.
type ipamMetrics struct{ vpc netdriver.IPAMMetrics }

func (a ipamMetrics) Metrics(ctx context.Context) []cloudwatch.SourceMetric {
	metrics := a.vpc.IpamMetrics(ctx)
	out := make([]cloudwatch.SourceMetric, 0, len(metrics))

	for _, m := range metrics {
		out = append(out, cloudwatch.SourceMetric{
			MetricName: m.MetricName, Value: m.Value, Unit: m.Unit, Dimensions: m.Dimensions,
		})
	}

	return out
}

// eksDiscovery adapts the EKS mock to the resourcediscovery KubernetesClusters
// capability, so EKS clusters and their node groups surface in Resource
// Explorer. Kept in the provider package (not services/) to avoid inverting
// the layering. The discovery engine stays free of provider imports.
type eksDiscovery struct{ m eksClusters }

func (a eksDiscovery) DiscoverClusters(ctx context.Context) ([]resourcediscovery.DiscoveredCluster, error) {
	names, err := a.m.ListClusters(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]resourcediscovery.DiscoveredCluster, 0, len(names))

	for _, name := range names {
		// Discovery is a shared, polled surface, so a DeleteCluster can race
		// between ListClusters and these per-cluster reads. A vanished cluster
		// (NotFound) is correct to omit. Skip it rather than fail the whole
		// walk, which engine.List would propagate into every provider's
		// inventory. Any other error is real and propagates.
		c, err := a.m.DescribeCluster(ctx, name)
		if cerrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return nil, err
		}

		ngs, err := a.m.ListNodegroups(ctx, name)
		if cerrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return nil, err
		}

		dc := resourcediscovery.DiscoveredCluster{Name: name, NodeGroups: resourcediscovery.NodeGroupsFromNames(ngs)}
		if c != nil {
			dc.ARN = c.ARN // use the EKS mock's own ARN verbatim
			// Keep Region in step with the verbatim ARN so the node-group ARN
			// (built from Region) and Resource.Region can't diverge from it.
			dc.Region = eksRegionFromARN(c.ARN)
			dc.Tags = c.Tags
		}

		out = append(out, dc)
	}

	return out, nil
}

// eksRegionFromARN pulls the region out of an EKS ARN
// (arn:aws:eks:<region>:<account>:cluster/<name>). Returns "" if unparseable,
// which leaves the walker to fall back to the engine's default region.
func eksRegionFromARN(arn string) string {
	const regionField = 3

	parts := strings.Split(arn, ":")
	if len(parts) <= regionField {
		return ""
	}

	return parts[regionField]
}

// cloudName labels every call of this provider for interceptors (Call.Cloud).
const cloudName = "aws"

// ocmCloudName labels the calls of the Red Hat cluster manager, whichever
// region's endpoint served them.
const ocmCloudName = "openshift"

// Provider holds all AWS services. Each service field with driver calls is
// the service's API: every driver call made through it runs the provider's
// interceptor chain. A field whose mock has no context-first method keeps
// the mock.
type Provider struct {
	S3                  *s3.API                   `snapshot:"s3"`
	EC2                 *ec2.API                  `snapshot:"ec2"`
	DynamoDB            *dynamodb.API             `snapshot:"dynamodb"`
	Lambda              *lambda.API               `snapshot:"lambda"`
	VPC                 *vpc.API                  `snapshot:"vpc"`
	CloudWatch          *cloudwatch.API           `snapshot:"cloudwatch"`
	IAM                 *iam.API                  `snapshot:"iam,global"`
	Route53             *route53.API              `snapshot:"route53,global"`
	ELB                 *elbv2.API                `snapshot:"elb"`
	SQS                 *sqs.API                  `snapshot:"sqs"`
	ElastiCache         *elasticache.API          `snapshot:"elasticache"`
	Keyspaces           *keyspaces.API            `snapshot:"keyspaces"`
	MemoryDB            *memorydb.API             `snapshot:"memorydb"`
	NetworkFirewall     *networkfirewall.API      `snapshot:"networkfirewall"`
	SecretsManager      *secretsmanager.API       `snapshot:"secretsmanager"`
	ACM                 *acm.API                  `snapshot:"acm"`
	KMS                 *kms.API                  `snapshot:"kms"`
	CloudWatchLogs      *cloudwatchlogs.API       `snapshot:"cloudwatchlogs"`
	SNS                 *sns.API                  `snapshot:"sns"`
	ECR                 *ecr.API                  `snapshot:"ecr"`
	EventBridge         *eventbridge.API          `snapshot:"eventbridge"`
	RDS                 *rds.API                  `snapshot:"rds"`
	Redshift            *redshift.API             `snapshot:"redshift"`
	EKS                 *eks.API                  `snapshot:"eks"`
	EMR                 *emr.API                  `snapshot:"emr"`
	Bedrock             *bedrock.API              `snapshot:"bedrock"`
	BedrockAgent        *bedrockagent.API         `snapshot:"bedrockagent"`
	BedrockAgentRuntime *bedrockagentruntime.API  `snapshot:"bedrockagentruntime"`
	SageMaker           *sagemaker.API            `snapshot:"sagemaker"`
	SSM                 *ssm.API                  `snapshot:"ssm"`
	ECS                 *ecs.API                  `snapshot:"ecs"`
	EFS                 *efs.API                  `snapshot:"efs"`
	Batch               *batch.API                `snapshot:"batch"`
	Kinesis             *kinesis.API              `snapshot:"kinesis"`
	KinesisVideo        *kinesisvideo.API         `snapshot:"kinesisvideo"`
	Location            *location.API             `snapshot:"location"`
	SESV2               *sesv2.API                `snapshot:"sesv2"`
	OpenSearch          *opensearch.API           `snapshot:"opensearch"`
	AppSync             *appsync.API              `snapshot:"appsync"`
	AppFlow             *appflow.API              `snapshot:"appflow"`
	MWAA                *mwaa.API                 `snapshot:"mwaa"`
	MQ                  *mq.API                   `snapshot:"mq"`
	CodeArtifact        *codeartifact.API         `snapshot:"codeartifact"`
	FIS                 *fis.API                  `snapshot:"fis"`
	Backup              *backup.API               `snapshot:"backup"`
	Grafana             *grafana.API              `snapshot:"grafana"`
	Scheduler           *eventbridgescheduler.API `snapshot:"scheduler"`
	AOSS                *aoss.API                 `snapshot:"aoss"`
	APS                 *aps.API                  `snapshot:"aps"`
	Kendra              *kendra.API               `snapshot:"kendra"`
	Kafka               *kafka.API                `snapshot:"kafka"`
	VPCLattice          *vpclattice.API           `snapshot:"vpclattice"`
	WAFv2               *wafv2.API                `snapshot:"wafv2"`
	Route53Resolver     *route53resolver.API      `snapshot:"route53resolver"`
	SFN                 *sfn.API                  `snapshot:"sfn"`
	ServiceQuotas       *servicequotas.API        `snapshot:"servicequotas"`
	CloudTrail          *cloudtrail.API           `snapshot:"cloudtrail"`
	Glue                *glue.API                 `snapshot:"glue"`
	Athena              *athena.API               `snapshot:"athena"`
	TimestreamWrite     *timestreamwrite.API      `snapshot:"timestreamwrite"`
	HealthLake          *healthlake.API           `snapshot:"healthlake"`
	AppRunner           *apprunner.API            `snapshot:"apprunner"`
	GlobalAccelerator   *globalaccelerator.API    `snapshot:"globalaccelerator,global"`
	Transfer            *transfer.API             `snapshot:"transfer"`
	Cognito             *cognito.API              `snapshot:"cognito"`
	Config              *configservice.API        `snapshot:"config"`
	GuardDuty           *guardduty.API            `snapshot:"guardduty"`
	APIGateway          *apigateway.API           `snapshot:"apigateway"`
	APIGatewayV2        *apigatewayv2.API         `snapshot:"apigatewayv2"`
	CloudFormation      *cloudformation.API       `snapshot:"cloudformation"`
	CloudFront          *cloudfront.API           `snapshot:"cloudfront,global"`
	// SavingsPlans holds the account's Savings Plans, shared by every region.
	SavingsPlans *savingsplans.API `snapshot:"savingsplans,global"`
	// STS holds the temporary credentials STS issued; they work in every region.
	STS *sts.API `snapshot:"sts,global"`
	// ResourceExplorer holds the region's Resource Explorer views, indexes and
	// default view.
	ResourceExplorer *resourceexplorer2.API `snapshot:"resourceexplorer"`
	// OCM is the account-wide ROSA cluster manager the AWS endpoint serves.
	OCM               *ocm.API `snapshot:"ocm,global"`
	ResourceDiscovery *resourcediscovery.Engine
	AccountID         string
	Region            string
	// EnforceAuth mirrors config.Options.EnforceAuth: when true the AWS wire
	// server verifies each request's SigV4 signature. Off by default.
	EnforceAuth bool
	// Clock mirrors config.Options.Clock: it drives SigV4 timestamp-expiry and
	// STS temporary-credential expiry when EnforceAuth is on. Threaded to the
	// wire server so a FakeClock stays deterministic there too.
	Clock config.Clock

	opts []config.Option // what Sibling builds another region from

	closeMu  sync.Mutex
	attached []io.Closer
}

// GlobalServices is the bundle of AWS services whose state is global: a single
// shared instance across every region rather than one per region. Real AWS
// isolates regional services (EC2, DynamoDB, SQS, …) per region but serves these
// from one global data plane: IAM users/roles, Route 53 hosted zones, CloudFront
// distributions, Global Accelerator accelerators, the account's Savings Plans
// and STS sessions are the same in every region, and the S3 bucket-name namespace
// (S3Names) is globally unique. OCM (ROSA clusters) is account-wide too.
//
// The RegionSet of the AWS server builds a fresh regional Provider per region but
// injects one shared GlobalServices into all of them (see NewRegional), so a
// cross-service wire from a regional service to a global one (e.g.
// EC2.SetInstanceProfileResolver(IAM)) resolves to the shared instance.
//
// S3 itself is REGIONAL (each region owns its bucket data plane so notifications
// and metrics wire to that region's SQS/SNS/Lambda/CloudWatch); only its NAME
// namespace is global, carried here as S3Names.
type GlobalServices struct {
	IAM               *iam.API
	Route53           *route53.API
	CloudFront        *cloudfront.API
	GlobalAccelerator *globalaccelerator.API
	SavingsPlans      *savingsplans.API
	STS               *sts.API
	OCM               *ocm.API
	S3Names           *s3.NameReservation
	// Backup holds the account-wide AWS Backup settings and lets copy jobs reach
	// the vaults of other Regions.
	Backup backup.Account
	// ResourceExplorer holds the Resource Explorer indexes and views of the
	// account, which one region's aggregator index reads for every region.
	ResourceExplorer *resourceexplorer2.Registry
}

// newGlobalServices constructs a fresh set of shared global services. Called
// once for a standalone provider, and once per RegionSet to seed the
// bundle every region provider then shares. Each global API is built here,
// once, on one chain (OCM on its own, as cloud "openshift"), so every region
// holds the same pointer and a global service is closed and ticked once.
func newGlobalServices(o *config.Options) *GlobalServices {
	chain := intercept.New(o, cloudName)

	return &GlobalServices{
		IAM:               iam.NewAPI(iam.New(o), chain, "iam"),
		Route53:           route53.NewAPI(route53.New(o), chain, "route53"),
		CloudFront:        cloudfront.NewAPI(cloudfront.New(o), chain, "cloudfront"),
		GlobalAccelerator: globalaccelerator.NewAPI(globalaccelerator.New(o), chain, "globalaccelerator"),
		SavingsPlans:      savingsplans.NewAPI(savingsplans.New(o), chain, "savingsplans"),
		STS:               sts.NewAPI(sts.New(o), chain, "sts"),
		OCM:               ocm.NewAPI(ocm.New(o), intercept.New(o, ocmCloudName), "ocm"),
		S3Names:           s3.NewNameReservation(),
		Backup:            backup.NewAccount(),
		ResourceExplorer:  resourceexplorer2.NewRegistry(),
	}
}

// Globals extracts the provider's shared global services so a RegionSet can
// inject the same bundle into freshly-built region providers via NewRegional.
func (p *Provider) Globals() *GlobalServices {
	return &GlobalServices{
		IAM:               p.IAM,
		Route53:           p.Route53,
		CloudFront:        p.CloudFront,
		GlobalAccelerator: p.GlobalAccelerator,
		SavingsPlans:      p.SavingsPlans,
		STS:               p.STS,
		OCM:               p.OCM,
		S3Names:           p.S3.NameReservation(),
		Backup:            p.Backup.Account(),
		ResourceExplorer:  p.ResourceExplorer.Registry(),
	}
}

// Sibling creates the provider of another region of the same emulator: it has
// the options of p and shares its global services.
func (p *Provider) Sibling(region string) *Provider {
	return NewRegional(p.Globals(), append(slices.Clone(p.opts), config.WithRegion(region))...)
}

// New creates a new AWS provider with all mock services, owning its own set of
// global services (the single-region default).
func New(opts ...config.Option) *Provider {
	return NewRegional(nil, opts...)
}

// NewRegional creates a regional AWS provider that SHARES the given global
// services instead of creating its own, so IAM/Route53/CloudFront/Global
// Accelerator state and the S3 bucket-name namespace are common to every region
// built with the same bundle. Pass config.WithRegion(region) to stamp the region
// onto this provider's regional resources. When shared is nil it behaves exactly
// like New.
func NewRegional(shared *GlobalServices, opts ...config.Option) *Provider {
	p := newProvider(config.NewOptions(opts...), shared)
	p.opts = opts

	return p
}

// newProviderMocks constructs every service mock for one provider, injecting the
// shared global services (g) so a region provider shares IAM/Route53/CloudFront/
// GlobalAccelerator (and the S3 name namespace) with its siblings while owning
// fresh regional services.
func newProviderMocks(o *config.Options, chain *intercept.Chain, g *GlobalServices) *Provider {
	return &Provider{
		S3:                  s3.NewAPI(s3.New(o), chain, "s3"),
		EC2:                 ec2.NewAPI(ec2.New(o), chain, "ec2"),
		DynamoDB:            dynamodb.NewAPI(dynamodb.New(o), chain, "dynamodb"),
		Lambda:              lambda.NewAPI(lambda.New(o), chain, "lambda"),
		VPC:                 vpc.NewAPI(vpc.New(o), chain, "vpc"),
		CloudWatch:          cloudwatch.NewAPI(cloudwatch.New(o), chain, "cloudwatch"),
		IAM:                 g.IAM,
		Route53:             g.Route53,
		ELB:                 elbv2.NewAPI(elbv2.New(o), chain, "elbv2"),
		SQS:                 sqs.NewAPI(sqs.New(o), chain, "sqs"),
		ElastiCache:         elasticache.NewAPI(elasticache.New(o), chain, "elasticache"),
		Keyspaces:           keyspaces.NewAPI(keyspaces.New(o), chain, "keyspaces"),
		MemoryDB:            memorydb.NewAPI(memorydb.New(o), chain, "memorydb"),
		NetworkFirewall:     networkfirewall.NewAPI(networkfirewall.New(o), chain, "networkfirewall"),
		SecretsManager:      secretsmanager.NewAPI(secretsmanager.New(o), chain, "secretsmanager"),
		ACM:                 acm.NewAPI(acm.New(o), chain, "acm"),
		KMS:                 kms.NewAPI(kms.New(o), chain, "kms"),
		CloudWatchLogs:      cloudwatchlogs.NewAPI(cloudwatchlogs.New(o), chain, "cloudwatchlogs"),
		SNS:                 sns.NewAPI(sns.New(o), chain, "sns"),
		ECR:                 ecr.NewAPI(ecr.New(o), chain, "ecr"),
		EventBridge:         eventbridge.NewAPI(eventbridge.New(o), chain, "eventbridge"),
		RDS:                 rds.NewAPI(rds.New(o), chain, "rds"),
		Redshift:            redshift.NewAPI(redshift.New(o), chain, "redshift"),
		EKS:                 eks.NewAPI(eks.New(o), chain, "eks"),
		EMR:                 emr.NewAPI(emr.New(o), chain, "emr"),
		Bedrock:             bedrock.NewAPI(bedrock.New(o), chain, "bedrock"),
		BedrockAgent:        bedrockagent.NewAPI(bedrockagent.New(o), chain, "bedrockagent"),
		BedrockAgentRuntime: bedrockagentruntime.NewAPI(bedrockagentruntime.New(o), chain, "bedrockagentruntime"),
		SageMaker:           sagemaker.NewAPI(sagemaker.New(o), chain, "sagemaker"),
		SSM:                 ssm.NewAPI(ssm.New(o), chain, "ssm"),
		ECS:                 ecs.NewAPI(ecs.New(o), chain, "ecs"),
		EFS:                 efs.NewAPI(efs.New(o), chain, "efs"),
		Batch:               batch.NewAPI(batch.New(o), chain, "batch"),
		Kinesis:             kinesis.NewAPI(kinesis.New(o), chain, "kinesis"),
		KinesisVideo:        kinesisvideo.NewAPI(kinesisvideo.New(o), chain, "kinesisvideo"),
		Location:            location.NewAPI(location.New(o), chain, "location"),
		SESV2:               sesv2.NewAPI(sesv2.New(o), chain, "sesv2"),
		OpenSearch:          opensearch.NewAPI(opensearch.New(o), chain, "opensearch"),
		AppSync:             appsync.NewAPI(appsync.New(o), chain, "appsync"),
		AppFlow:             appflow.NewAPI(appflow.New(o), chain, "appflow"),
		MWAA:                mwaa.NewAPI(mwaa.New(o), chain, "mwaa"),
		MQ:                  mq.NewAPI(mq.New(o), chain, "mq"),
		CodeArtifact:        codeartifact.NewAPI(codeartifact.New(o), chain, "codeartifact"),
		FIS:                 fis.NewAPI(fis.New(o), chain, "fis"),
		Backup:              backup.NewAPI(backup.New(o), chain, "backup"),
		Grafana:             grafana.NewAPI(grafana.New(o), chain, "grafana"),
		Scheduler:           eventbridgescheduler.NewAPI(eventbridgescheduler.New(o), chain, "eventbridgescheduler"),
		AOSS:                aoss.NewAPI(aoss.New(o), chain, "aoss"),
		APS:                 aps.NewAPI(aps.New(o), chain, "aps"),
		Kendra:              kendra.NewAPI(kendra.New(o), chain, "kendra"),
		Kafka:               kafka.NewAPI(kafka.New(o), chain, "kafka"),
		VPCLattice:          vpclattice.NewAPI(vpclattice.New(o), chain, "vpclattice"),
		WAFv2:               wafv2.NewAPI(wafv2.New(o), chain, "wafv2"),
		Route53Resolver:     route53resolver.NewAPI(route53resolver.New(o), chain, "route53resolver"),
		SFN:                 sfn.NewAPI(sfn.New(o), chain, "sfn"),
		ServiceQuotas:       servicequotas.NewAPI(servicequotas.New(o), chain, "servicequotas"),
		CloudTrail:          cloudtrail.NewAPI(cloudtrail.New(o), chain, "cloudtrail"),
		Glue:                glue.NewAPI(glue.New(o), chain, "glue"),
		Athena:              athena.NewAPI(athena.New(o), chain, "athena"),
		TimestreamWrite:     timestreamwrite.NewAPI(timestreamwrite.New(o), chain, "timestreamwrite"),
		HealthLake:          healthlake.NewAPI(healthlake.New(o), chain, "healthlake"),
		AppRunner:           apprunner.NewAPI(apprunner.New(o), chain, "apprunner"),
		GlobalAccelerator:   g.GlobalAccelerator,
		Transfer:            transfer.NewAPI(transfer.New(o), chain, "transfer"),
		Cognito:             cognito.NewAPI(cognito.New(o), chain, "cognito"),
		Config:              configservice.NewAPI(configservice.New(o), chain, "configservice"),
		GuardDuty:           guardduty.NewAPI(guardduty.New(o), chain, "guardduty"),
		APIGateway:          apigateway.NewAPI(apigateway.New(o), chain, "apigateway"),
		APIGatewayV2:        apigatewayv2.NewAPI(apigatewayv2.New(o), chain, "apigatewayv2"),
		CloudFront:          g.CloudFront,
		SavingsPlans:        g.SavingsPlans,
		STS:                 g.STS,
		ResourceExplorer:    resourceexplorer2.NewAPI(resourceexplorer2.NewInRegistry(o, g.ResourceExplorer), chain, "resourceexplorer2"),
		OCM:                 g.OCM,
		AccountID:           o.AccountID,
		Region:              o.Region,
		EnforceAuth:         o.EnforceAuth,
		Clock:               o.Clock,
	}
}

// wireAppFlow gives AppFlow the services its flow runs report to (CloudWatch and
// the default EventBridge bus) and the Lambda functions that describe custom
// connectors.
func wireAppFlow(p *Provider) {
	p.AppFlow.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.AppFlow.SetEventPublisher(p.EventBridge.Mock)
	p.AppFlow.SetLambdaInvoker(p.Lambda.Mock)
}

// wireBedrockAgentRuntime links Bedrock Agents to the services they use: the
// control plane's ingestion jobs read S3; the runtime reads agents, aliases,
// knowledge bases and flows from the control plane, answers with the Bedrock
// model runtime, applies Bedrock guardrails, runs Lambda-backed action groups,
// reads S3 external sources and publishes AWS/Bedrock/Agents metrics.
func wireBedrockAgentRuntime(p *Provider) {
	p.BedrockAgent.SetObjectStore(p.S3.Mock)
	p.BedrockAgent.SetRoleAuthorizer(p.IAM.Mock)
	p.BedrockAgentRuntime.SetControlPlane(p.BedrockAgent.Mock)
	p.BedrockAgentRuntime.SetModels(p.Bedrock.Mock)
	p.BedrockAgentRuntime.SetGuardrails(p.Bedrock.Mock)
	p.BedrockAgentRuntime.SetLambda(p.Lambda.Mock)
	p.BedrockAgentRuntime.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.BedrockAgentRuntime.SetObjectStore(p.S3.Mock)
	p.TimestreamWrite.SetObjectStore(p.S3.Mock)
	p.Route53Resolver.SetObjectStore(p.S3.Mock)
	p.AppSync.SetCertificateResolver(p.ACM.Mock)
}

// newProvider builds a provider, using the supplied shared global services when
// non-nil (multi-region) or a fresh bundle when nil (standalone). The global
// struct fields are assigned BEFORE the cross-service Set* wiring runs, so every
// regional→global wire (e.g. EC2→IAM) points at the shared instance.
func newProvider(o *config.Options, shared *GlobalServices) *Provider {
	g := shared
	if g == nil {
		g = newGlobalServices(o)
	}

	chain := intercept.New(o, cloudName)
	p := newProviderMocks(o, chain, g)
	// S3 is regional but shares the global bucket-name namespace, so a name taken
	// in any region blocks a create in another (BucketAlreadyExists).
	p.S3.SetNameReservation(g.S3Names)
	p.Backup.JoinAccount(g.Backup)
	p.EC2.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.S3.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.DynamoDB.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.Lambda.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.SQS.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.ElastiCache.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.MemoryDB.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.CloudWatchLogs.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	// CloudWatch Logs -> KMS: a log group key (CreateLogGroup kmsKeyId,
	// AssociateKmsKey) must be an existing, enabled KMS key.
	p.CloudWatchLogs.SetKeyResolver(p.KMS.Mock)
	p.SNS.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.ECR.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.ECS.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.ELB.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.EventBridge.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.RDS.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	// RDS event subscriptions deliver matching events to their SNS topics.
	p.RDS.SetSNSPublisher(p.SNS.Mock)
	p.Kinesis.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.SFN.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.AppRunner.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.AppRunner.SetLogSink(p.CloudWatchLogs.Mock)
	p.AppRunner.SetNetworkResolver(p.VPC.Mock)
	p.Kendra.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.APIGateway.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.APIGatewayV2.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.APIGateway.SetLogSink(p.CloudWatchLogs.Mock)
	p.APIGatewayV2.SetLogSink(p.CloudWatchLogs.Mock)
	p.Athena.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.Athena.SetCatalog(p.Glue.Mock)
	wireEMR(p)
	wireAppFlow(p)
	wireBedrockAgentRuntime(p)
	p.RDS.SetSubnetResolver(p.VPC.Mock)
	p.ElastiCache.SetSubnetResolver(p.VPC.Mock)
	p.ElastiCache.SetSecurityGroupResolver(p.VPC.Mock)
	p.EC2.SetSubnetResolver(p.VPC.Mock)
	p.AOSS.SetNetworkResolver(p.VPC.Mock)
	// RunInstances materializes the instance's primary (eth0) ENI in the VPC, and
	// TerminateInstances releases it. That's why a running instance's interface
	// blocks DeleteSubnet / DeleteSecurityGroup the way real EC2 does.
	p.EC2.SetNetworking(p.VPC.Mock)
	// VPC Lattice refuses a service-network VPC association for a VPC that does not exist.
	p.VPCLattice.SetNetworking(p.VPC.Mock)
	// A load balancer's VpcId is derived from its subnets, matching ELBv2.
	p.ELB.SetSubnetResolver(p.VPC.Mock)
	// RegisterTargets checks instance and lambda targets exist, as ELBv2 does.
	p.ELB.SetInstanceResolver(p.EC2.Mock)
	// An address or a network interface goes only to an instance that exists.
	p.VPC.SetInstanceResolver(p.EC2.Mock)
	p.ELB.SetFunctionResolver(p.Lambda.Mock)
	// Trust stores read CA bundles and revocation lists from S3.
	p.ELB.SetObjectStore(p.S3.Mock)
	// EFS mount targets derive their VpcId and AZ from the subnet, so all mount
	// targets of a file system share a VpcId and each reflects its subnet's zone.
	p.EFS.SetSubnetResolver(p.VPC.Mock)
	// A firewall's subnets sit in the zones the subnets really are in, and a firewall
	// takes at most one subnet per zone.
	p.NetworkFirewall.SetSubnetResolver(p.VPC.Mock)
	p.EFS.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	// An IamInstanceProfile passed to RunInstances resolves through IAM so the
	// role->profile->instance chain reads back on DescribeInstances.
	p.EC2.SetInstanceProfileResolver(p.IAM.Mock)
	// Secrets Manager and SSM SecureString values are encrypted through real KMS
	// (envelope encryption): a KmsKeyId is validated to exist, the value is stored
	// as genuine ciphertext, and a later disabled/deleted key makes reads fail as
	// in AWS. Both services share one Envelope over the KMS backend.
	kmsCrypto := kmscrypto.New(p.KMS.Mock)
	p.SecretsManager.SetKMSCrypto(kmsCrypto)
	p.SSM.SetKMSCrypto(kmsCrypto)
	p.SSM.SetInstanceResolver(p.EC2.Mock)
	// Run Command writes invocation output to the command's OutputS3BucketName.
	p.SSM.SetOutputStore(p.S3.Mock)
	// ECS-registered container instances surface as managed EC2 instances, so
	// #159 (ECS) composes with #300 (EC2 managed-resource visibility).
	p.ECS.SetManagedInstanceLauncher(p.EC2.Mock)
	// Engine-backed ECS tasks push their awslogs container output to CloudWatch Logs.
	p.ECS.SetLogSink(p.CloudWatchLogs.Mock)
	// Lambda invocations write START/END/REPORT lines (and captured stdout/stderr
	// on the real-engine path) to CloudWatch Logs under /aws/lambda/<name>.
	p.Lambda.SetLogSink(p.CloudWatchLogs.Mock)
	// A service's loadBalancers[] register/deregister RUNNING tasks with their
	// ELBv2 target group as the scheduler converges/drains the service.
	p.ECS.SetTargetRegistrar(p.ELB.Mock)
	p.Redshift.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	// A Redshift cluster subnet group derives its VpcId and per-subnet AZs from
	// the member subnets, matching RDS/ElastiCache DB subnet groups.
	p.Redshift.SetSubnetResolver(p.VPC.Mock)
	// A Redshift event subscription checks that its SNS topic exists.
	p.Redshift.SetTopicLookup(p.SNS.Mock)
	// Redshift events go to the SNS topics of the matching subscriptions.
	p.Redshift.SetSNSPublisher(p.SNS.Mock)
	// Redshift EnableLogging checks that its log bucket exists.
	p.Redshift.SetBucketLookup(p.S3.Mock)
	p.EKS.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	// An EKS cluster's resourcesVpcConfig.vpcId is derived from its subnets,
	// matching real EKS (which auto-creates the cluster SG and infers the VPC).
	p.EKS.SetSubnetResolver(p.VPC.Mock)
	p.SageMaker.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	// MSK publishes DEFAULT-level AWS/Kafka metrics for each ACTIVE provisioned
	// cluster once a minute, from the serve scheduler (see Tickables).
	p.Kafka.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.OpenSearch.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	// CloudWatch alarm -> SNS: an alarm state transition fires its configured
	// SNS-topic actions, fanning a notification out to the topic's subscribers.
	p.CloudWatch.SetSNSPublisher(p.SNS.Mock)
	// IPAM metrics are computed from the VPC state when CloudWatch reads them.
	p.CloudWatch.SetMetricSource(netdriver.IpamMetricNamespace, ipamMetrics{p.VPC.Mock})
	// SNS -> SQS fan-out: publishes deliver to SQS-protocol subscriptions.
	p.SNS.SetSQSDeliverer(p.SQS.Mock)
	p.SQS.SetPolicyEvaluator(p.IAM.Mock)
	// SNS -> Lambda fan-out: publishes invoke lambda-protocol subscriptions with
	// the SNS Records event (reuses the shared InvokeExternal choke point).
	p.SNS.SetLambdaInvoker(p.Lambda.Mock)
	// Lambda async failure -> DLQ / destination: a failed asynchronous (Event)
	// invoke routes its event to the function's DeadLetterConfig queue/topic and
	// its OnFailure/OnSuccess async destinations via the SQS/SNS mocks. Re-entry
	// is bounded by the shared InvokeExternal recursion guard.
	p.Lambda.SetAsyncDestinationTargets(p.SQS.Mock, p.SNS.Mock)
	// EventBridge -> targets: matched rules deliver events to their first-class
	// target types: SQS queues, Lambda functions (ASYNC), SNS topics, and Step
	// Functions state machines (ASYNC). Lambda reuses the shared InvokeExternal
	// choke point so its recursion guard bounds re-entrant event loops.
	p.EventBridge.SetSQSDeliverer(p.SQS.Mock)
	p.EventBridge.SetLambdaInvoker(p.Lambda.Mock)
	p.EventBridge.SetSNSPublisher(p.SNS.Mock)
	p.EventBridge.SetStepFunctionsStarter(p.SFN.Mock)
	wireLifecycleEvents(p)
	// Step Functions -> Lambda: a Task state (arn:aws:states:::lambda:invoke or a
	// bare Lambda function ARN) invokes the function synchronously through the
	// recursion-guarded InvokeSync seam, so a Task->Lambda->StartExecution->Task
	// cycle terminates at recursionguard.MaxDepth instead of overflowing.
	p.SFN.SetLambdaSyncInvoker(p.Lambda.Mock)
	// Step Functions -> SQS/SNS/DynamoDB: the optimized (and aws-sdk) sqs:sendMessage,
	// sns:publish and dynamodb:getItem/putItem/updateItem/deleteItem Task
	// integrations act on the real backends through their driver surfaces.
	p.SFN.SetQueueSender(p.SQS.Mock)
	p.SFN.SetTopicPublisher(p.SNS.Mock)
	p.SFN.SetItemStore(p.DynamoDB.Mock)
	// API Gateway -> Lambda: a data-plane request to a deployed REST API resolves
	// its AWS_PROXY integration to a Lambda ARN and invokes the function through
	// the same recursion-guarded InvokeSync seam, returning the function's
	// {statusCode,headers,body} as the HTTP response.
	p.APIGateway.SetLambdaInvoker(p.Lambda.Mock)
	// API Gateway v2 (HTTP APIs) invokes Lambda the same way, and the two flavors
	// share the execute-api host namespace, so neither may mint an id the other uses.
	p.APIGatewayV2.SetLambdaInvoker(p.Lambda.Mock)
	p.APIGateway.SetIDReserved(p.APIGatewayV2.HasAPI)
	p.APIGatewayV2.SetIDReserved(p.APIGateway.HasRestAPI)
	wirePostBuildServices(o, chain, p)

	p.ResourceDiscovery = resourcediscovery.New(
		resourcediscovery.ProviderAWS, o.AccountID, o.Region, awsDrivers(p),
	).Intercepted(chain, "resourcegroupstaggingapi")
	// Last, once the services it lists are wired: a search from another region
	// may read it at once.
	p.ResourceExplorer.SetInventory(p.ResourceDiscovery.Raw())

	return p
}

// wirePostBuildServices runs the cross-service wiring that must happen after
// every service mock exists: the Lambda event-source delivery seams, and the
// CloudFormation orchestrator, whose provisioner registry reads the live service
// mocks. It is split out of New so the factory stays within the function-length
// budget; the wiring-parity test scans this helper as if it were New().
func wirePostBuildServices(o *config.Options, chain *intercept.Chain, p *Provider) {
	// EventBridge connections keep their credentials in a real Secrets Manager
	// secret (events!connection/<name>/<id>), as AWS does.
	p.EventBridge.SetConnectionSecretStore(p.SecretsManager.Mock)
	// S3 event notifications deliver to their configured targets: SQS queues,
	// SNS topics, and Lambda functions.
	p.S3.SetSQSDeliverer(p.SQS.Mock)
	// CreateTrail checks that its delivery bucket exists.
	p.CloudTrail.SetBucketLookup(p.S3.Mock)
	p.S3.SetSNSPublisher(p.SNS.Mock)
	p.S3.SetLambdaInvoker(p.Lambda.Mock)
	// DynamoDB Streams -> Lambda: writes to a stream-enabled table invoke the
	// stream's event-source-mapping targets (mirrors the S3 -> Lambda wiring).
	p.DynamoDB.SetStreamInvoker(p.Lambda.Mock)
	// SQS -> Lambda: a message sent to a queue invokes the queue's
	// event-source-mapping target(s), deleting the message on success or
	// leaving it for DLQ redrive on failure (mirrors the DynamoDB Streams wiring).
	p.SQS.SetEventSourceInvoker(p.Lambda.Mock)
	// Kinesis -> Lambda: records written to a stream (PutRecord/PutRecords)
	// deliver a Kinesis-shaped event batch to the stream's event-source-mapping
	// target(s) (mirrors the DynamoDB Streams -> Lambda wiring).
	p.Kinesis.SetLambdaInvoker(p.Lambda.Mock)
	// CloudWatch Logs subscription filters -> Lambda: log events matching a
	// subscription filter's pattern are delivered (gzipped awslogs payload) to
	// the filter's Lambda destination on PutLogEvents.
	p.CloudWatchLogs.SetLambdaInvoker(p.Lambda.Mock)
	// CloudWatch Logs export tasks write log events to an S3 bucket.
	p.CloudWatchLogs.SetExportStore(p.S3.Mock)
	// CloudFormation is an orchestrator: it provisions each stack resource by
	// calling the matching service driver, so its registry is built from the
	// live mocks rather than a store of its own.
	p.CloudFormation = cloudformation.NewAPI(cloudformation.New(o), chain, "cloudformation")
	p.CloudFormation.SetRegistry(cloudformationRegistry(p))
	p.CloudFormation.SetTemplateFetcher(cloudformationTemplateFetcher(p))
	p.CloudFormation.SetParameterReader(cloudformationParameterReader(p))
	// The AWS Config recorder records the resources the discovery engine lists,
	// delivers snapshots to S3, notifies EventBridge and SNS, and reads
	// conformance pack templates from S3.
	p.Config.SetInventory(configInventory{p}.list)
	p.Config.SetSnapshotStore(p.S3.Mock)
	p.Config.SetEventPublisher(p.EventBridge.Mock)
	p.Config.SetTopicPublisher(p.SNS.Mock)
	p.Config.SetTemplateFetcher(configTemplateFetcher(p))

	// AWS Backup state changes go to EventBridge, CloudWatch and the SNS topics
	// of vault notifications.
	p.Backup.SetEventPublisher(p.EventBridge.Mock)
	p.Backup.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.Backup.SetSNS(backupTopics{p.SNS.Mock})
	wireBackup(p)

	// Service Quotas records request status changes in CloudTrail, and puts them
	// on the default EventBridge bus while a trail is logging.
	p.ServiceQuotas.SetTrail(p.CloudTrail.Mock)
}

// wireLifecycleEvents points each service's native lifecycle events at the
// default EventBridge bus, the way real AWS services publish them to the
// account's default bus automatically (EC2 instance state changes, ECS task
// state changes, Step Functions execution status changes, ...). A rule on the
// default bus matching the real event pattern then fires in cloudemu too.
//
// EKS is deliberately absent: real EKS publishes no native cluster/nodegroup
// status events to EventBridge (only CloudTrail API-call events).
func wireLifecycleEvents(p *Provider) {
	p.EC2.SetEventPublisher(p.EventBridge.Mock)
	p.ECS.SetEventPublisher(p.EventBridge.Mock)
	p.SFN.SetEventPublisher(p.EventBridge.Mock)
	p.ECR.SetEventPublisher(p.EventBridge.Mock)
	p.SSM.SetEventPublisher(p.EventBridge.Mock)
	p.Glue.SetEventPublisher(p.EventBridge.Mock)
	p.CloudWatch.SetEventPublisher(p.EventBridge.Mock)
	p.SageMaker.SetEventPublisher(p.EventBridge.Mock)
	p.Batch.SetEventPublisher(p.EventBridge.Mock)
	p.CodeArtifact.SetEventPublisher(p.EventBridge.Mock)
	p.ServiceQuotas.SetEventPublisher(p.EventBridge.Mock)
}

// wireEMR connects EMR to CloudWatch for its cluster metrics and to the default
// EventBridge bus for its cluster and step state changes.
func wireEMR(p *Provider) {
	p.EMR.SetMonitoring(p.CloudWatch.Mock.AutoMetrics())
	p.EMR.SetEventPublisher(p.EventBridge.Mock)
}

// awsDrivers assembles the resource-discovery driver set from the provider's
// services. It is split out of New so the factory stays within the
// function-length budget.
func awsDrivers(p *Provider) *resourcediscovery.Drivers {
	return &resourcediscovery.Drivers{
		Compute:      p.EC2.Mock,
		Networking:   p.VPC.Mock,
		Storage:      p.S3.Mock,
		Database:     p.DynamoDB.Mock,
		Serverless:   p.Lambda.Mock,
		Kubernetes:   eksDiscovery{p.EKS.Mock},
		RelationalDB: rdsDiscovery{m: p.RDS.Mock, redshift: p.Redshift.Mock},
		Secrets:      p.SecretsManager.Mock,
		ContainerReg: p.ECR.Mock,
		MessageQueue: p.SQS.Mock,
		Notification: p.SNS.Mock,
		DNS:          p.Route53.Mock,
		Logging:      p.CloudWatchLogs.Mock,
		Cache:        p.ElastiCache.Mock,
		LoadBalancer: p.ELB.Mock,
		Monitoring:   p.CloudWatch.Mock,
		IAM:          p.IAM.Mock,
		// Taggers extends the Resource Groups Tagging API to every other AWS
		// service that carries a tag store but has no discovery-driver hook here,
		// routing each ARN to the service's own tag methods.
		Taggers: awsTaggers(p),
		Extra: []resourcediscovery.GenericResources{
			sagemakerDiscovery{p.SageMaker.Mock},
			taggedDiscovery{p},
		},
	}
}

// Tickables returns the services that do time-driven work, found by
// lifecycle.Discover, in the order one tick runs them: the monitoring service
// after the services that publish metrics (see config.TickPhaser). The serve
// background ticker calls each one on its interval.
func (p *Provider) Tickables() []config.Tickable {
	return lifecycle.Ticks(lifecycle.Discover(p).Tickables)
}

// Close stops the background work of every service (found by
// lifecycle.Discover, like the snapshot services). A reset, a restore and
// shutdown call it on the provider they replace, so no delivery, drain or
// session of the old state keeps running. It never closes an engine: engines
// belong to whoever passed them in (serve closes its own after the final
// save). It is safe to call more than once.
func (p *Provider) Close() error {
	p.closeMu.Lock()
	attached := slices.Clone(p.attached)
	p.closeMu.Unlock()

	return lifecycle.CloseAll(lifecycle.Discover(p).Closers, attached)
}

// CloseWith makes Close close c too. A server built from p alone passes the
// regions it adds to p.
func (p *Provider) CloseWith(c io.Closer) {
	p.closeMu.Lock()
	defer p.closeMu.Unlock()

	p.attached = append(p.attached, c)
}

// SnapshotServices returns every service the provider snapshots, keyed by the
// snapshot tag on its field. The global services are included; the serve
// layer splits them out with snapshot.Discover.
func (p *Provider) SnapshotServices() (snapshot.Services, error) {
	global, regional, err := snapshot.Discover(p)
	if err != nil {
		return nil, err
	}

	maps.Copy(regional, global)

	return regional, nil
}
