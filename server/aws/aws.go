// Package aws assembles CloudEmu's AWS-compatible HTTP server.
//
// New takes a Drivers bundle and returns a *server.Server preloaded with the
// handler for each non-nil driver. Consumers that want a single service can
// skip this package and register the handler directly on their own
// server.Server.
package aws

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/quota"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	ec2prov "github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	eksdriver "github.com/stackshy/cloudemu/v2/providers/aws/eks/driver"
	rxprov "github.com/stackshy/cloudemu/v2/providers/aws/resourceexplorer2"
	spprov "github.com/stackshy/cloudemu/v2/providers/aws/savingsplans"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	acmsrv "github.com/stackshy/cloudemu/v2/server/aws/acm"
	aosssrv "github.com/stackshy/cloudemu/v2/server/aws/aoss"
	apigatewaysrv "github.com/stackshy/cloudemu/v2/server/aws/apigateway"
	apigatewayv2srv "github.com/stackshy/cloudemu/v2/server/aws/apigatewayv2"
	appflowsrv "github.com/stackshy/cloudemu/v2/server/aws/appflow"
	apprunnersrv "github.com/stackshy/cloudemu/v2/server/aws/apprunner"
	appsyncsrv "github.com/stackshy/cloudemu/v2/server/aws/appsync"
	apssrv "github.com/stackshy/cloudemu/v2/server/aws/aps"
	athenasrv "github.com/stackshy/cloudemu/v2/server/aws/athena"
	backupsrv "github.com/stackshy/cloudemu/v2/server/aws/backup"
	batchsrv "github.com/stackshy/cloudemu/v2/server/aws/batch"
	"github.com/stackshy/cloudemu/v2/server/aws/bedrock"
	"github.com/stackshy/cloudemu/v2/server/aws/bedrockagent"
	"github.com/stackshy/cloudemu/v2/server/aws/bedrockagentruntime"
	cloudformationsrv "github.com/stackshy/cloudemu/v2/server/aws/cloudformation"
	cloudfrontsrv "github.com/stackshy/cloudemu/v2/server/aws/cloudfront"
	cloudtrailsrv "github.com/stackshy/cloudemu/v2/server/aws/cloudtrail"
	"github.com/stackshy/cloudemu/v2/server/aws/cloudwatch"
	cloudwatchlogssrv "github.com/stackshy/cloudemu/v2/server/aws/cloudwatchlogs"
	codeartifactsrv "github.com/stackshy/cloudemu/v2/server/aws/codeartifact"
	cognitosrv "github.com/stackshy/cloudemu/v2/server/aws/cognito"
	configservicesrv "github.com/stackshy/cloudemu/v2/server/aws/configservice"
	costexplorersrv "github.com/stackshy/cloudemu/v2/server/aws/costexplorer"
	"github.com/stackshy/cloudemu/v2/server/aws/dynamodb"
	"github.com/stackshy/cloudemu/v2/server/aws/ec2"
	"github.com/stackshy/cloudemu/v2/server/aws/ecr"
	ecssrv "github.com/stackshy/cloudemu/v2/server/aws/ecs"
	efssrv "github.com/stackshy/cloudemu/v2/server/aws/efs"
	"github.com/stackshy/cloudemu/v2/server/aws/eks"
	"github.com/stackshy/cloudemu/v2/server/aws/elasticache"
	"github.com/stackshy/cloudemu/v2/server/aws/elbv2"
	emrsrv "github.com/stackshy/cloudemu/v2/server/aws/emr"
	"github.com/stackshy/cloudemu/v2/server/aws/eventbridge"
	schedulersrv "github.com/stackshy/cloudemu/v2/server/aws/eventbridgescheduler"
	fissrv "github.com/stackshy/cloudemu/v2/server/aws/fis"
	globalacceleratorsrv "github.com/stackshy/cloudemu/v2/server/aws/globalaccelerator"
	gluesrv "github.com/stackshy/cloudemu/v2/server/aws/glue"
	grafanasrv "github.com/stackshy/cloudemu/v2/server/aws/grafana"
	guarddutysrv "github.com/stackshy/cloudemu/v2/server/aws/guardduty"
	healthlakesrv "github.com/stackshy/cloudemu/v2/server/aws/healthlake"
	"github.com/stackshy/cloudemu/v2/server/aws/iam"
	kafkasrv "github.com/stackshy/cloudemu/v2/server/aws/kafka"
	kendrasrv "github.com/stackshy/cloudemu/v2/server/aws/kendra"
	keyspacessrv "github.com/stackshy/cloudemu/v2/server/aws/keyspaces"
	kinesissrv "github.com/stackshy/cloudemu/v2/server/aws/kinesis"
	kinesisvideosrv "github.com/stackshy/cloudemu/v2/server/aws/kinesisvideo"
	kmssrv "github.com/stackshy/cloudemu/v2/server/aws/kms"
	"github.com/stackshy/cloudemu/v2/server/aws/lambda"
	locationsrv "github.com/stackshy/cloudemu/v2/server/aws/location"
	memorydbsrv "github.com/stackshy/cloudemu/v2/server/aws/memorydb"
	mqsrv "github.com/stackshy/cloudemu/v2/server/aws/mq"
	mwaasrv "github.com/stackshy/cloudemu/v2/server/aws/mwaa"
	networkfirewallsrv "github.com/stackshy/cloudemu/v2/server/aws/networkfirewall"
	opensearchsrv "github.com/stackshy/cloudemu/v2/server/aws/opensearch"
	"github.com/stackshy/cloudemu/v2/server/aws/rds"
	"github.com/stackshy/cloudemu/v2/server/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/aws/resourceexplorer2"
	"github.com/stackshy/cloudemu/v2/server/aws/resourcegroupstaggingapi"
	"github.com/stackshy/cloudemu/v2/server/aws/route53"
	route53resolversrv "github.com/stackshy/cloudemu/v2/server/aws/route53resolver"
	"github.com/stackshy/cloudemu/v2/server/aws/s3"
	"github.com/stackshy/cloudemu/v2/server/aws/s3control"
	sagemakersrv "github.com/stackshy/cloudemu/v2/server/aws/sagemaker"
	savingsplanssrv "github.com/stackshy/cloudemu/v2/server/aws/savingsplans"
	secretsmanagersrv "github.com/stackshy/cloudemu/v2/server/aws/secretsmanager"
	servicequotassrv "github.com/stackshy/cloudemu/v2/server/aws/servicequotas"
	sesv2srv "github.com/stackshy/cloudemu/v2/server/aws/sesv2"
	sfnsrv "github.com/stackshy/cloudemu/v2/server/aws/sfn"
	"github.com/stackshy/cloudemu/v2/server/aws/sns"
	"github.com/stackshy/cloudemu/v2/server/aws/sqs"
	ssmsrv "github.com/stackshy/cloudemu/v2/server/aws/ssm"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	timestreamwritesrv "github.com/stackshy/cloudemu/v2/server/aws/timestreamwrite"
	transfersrv "github.com/stackshy/cloudemu/v2/server/aws/transfer"
	vpclatticesrv "github.com/stackshy/cloudemu/v2/server/aws/vpclattice"
	wafv2srv "github.com/stackshy/cloudemu/v2/server/aws/wafv2"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
	acmdriver "github.com/stackshy/cloudemu/v2/services/acm/driver"
	aossdriver "github.com/stackshy/cloudemu/v2/services/aoss/driver"
	apigatewaydriver "github.com/stackshy/cloudemu/v2/services/apigateway/driver"
	apigatewayv2driver "github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
	appflowdriver "github.com/stackshy/cloudemu/v2/services/appflow/driver"
	apprunnerdriver "github.com/stackshy/cloudemu/v2/services/apprunner/driver"
	appsyncdriver "github.com/stackshy/cloudemu/v2/services/appsync/driver"
	apsdriver "github.com/stackshy/cloudemu/v2/services/aps/driver"
	athenadriver "github.com/stackshy/cloudemu/v2/services/athena/driver"
	backupdriver "github.com/stackshy/cloudemu/v2/services/backup/driver"
	batchdriver "github.com/stackshy/cloudemu/v2/services/batch/driver"
	bedrockdriver "github.com/stackshy/cloudemu/v2/services/bedrock/driver"
	bedrockagentdriver "github.com/stackshy/cloudemu/v2/services/bedrockagent/driver"
	bedrockagentruntimedriver "github.com/stackshy/cloudemu/v2/services/bedrockagentruntime/driver"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	cfnsvc "github.com/stackshy/cloudemu/v2/services/cloudformation"
	cloudfrontdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
	cloudtraildriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
	codeartifactdriver "github.com/stackshy/cloudemu/v2/services/codeartifact/driver"
	cognitodriver "github.com/stackshy/cloudemu/v2/services/cognito/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	configservicedriver "github.com/stackshy/cloudemu/v2/services/configservice/driver"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	"github.com/stackshy/cloudemu/v2/services/cost"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	ecsdriver "github.com/stackshy/cloudemu/v2/services/ecs/driver"
	efsdriver "github.com/stackshy/cloudemu/v2/services/efs/driver"
	emrdriver "github.com/stackshy/cloudemu/v2/services/emr/driver"
	schedulerdriver "github.com/stackshy/cloudemu/v2/services/eventbridgescheduler/driver"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	fisdriver "github.com/stackshy/cloudemu/v2/services/fis/driver"
	globalacceleratordriver "github.com/stackshy/cloudemu/v2/services/globalaccelerator/driver"
	gluedriver "github.com/stackshy/cloudemu/v2/services/glue/driver"
	grafanadriver "github.com/stackshy/cloudemu/v2/services/grafana/driver"
	guarddutydriver "github.com/stackshy/cloudemu/v2/services/guardduty/driver"
	healthlakedriver "github.com/stackshy/cloudemu/v2/services/healthlake/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	kafkadriver "github.com/stackshy/cloudemu/v2/services/kafka/driver"
	kendradriver "github.com/stackshy/cloudemu/v2/services/kendra/driver"
	ksdriver "github.com/stackshy/cloudemu/v2/services/keyspaces/driver"
	kinesisdriver "github.com/stackshy/cloudemu/v2/services/kinesis/driver"
	kinesisvideodriver "github.com/stackshy/cloudemu/v2/services/kinesisvideo/driver"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	locationdriver "github.com/stackshy/cloudemu/v2/services/location/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
	mdbdriver "github.com/stackshy/cloudemu/v2/services/memorydb/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	amazonmqdriver "github.com/stackshy/cloudemu/v2/services/mq/driver"
	mwaadriver "github.com/stackshy/cloudemu/v2/services/mwaa/driver"
	nfdriver "github.com/stackshy/cloudemu/v2/services/networkfirewall/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	notifdriver "github.com/stackshy/cloudemu/v2/services/notification/driver"
	opensearchdriver "github.com/stackshy/cloudemu/v2/services/opensearch/driver"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	route53resolverdriver "github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
	sagemakerdriver "github.com/stackshy/cloudemu/v2/services/sagemaker/driver"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	sesv2driver "github.com/stackshy/cloudemu/v2/services/sesv2/driver"
	sfndriver "github.com/stackshy/cloudemu/v2/services/sfn/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
	timestreamwritedriver "github.com/stackshy/cloudemu/v2/services/timestreamwrite/driver"
	transferdriver "github.com/stackshy/cloudemu/v2/services/transfer/driver"
	vpclatticedriver "github.com/stackshy/cloudemu/v2/services/vpclattice/driver"
	wafv2driver "github.com/stackshy/cloudemu/v2/services/wafv2/driver"
)

// Drivers bundles the driver interfaces the AWS server can expose. Leave a
// field nil to omit that service; the server returns 501 Not Implemented for
// any request that no registered handler matches.
type Drivers struct {
	S3                  storagedriver.Bucket
	DynamoDB            dbdriver.Database
	EC2                 computedriver.Compute
	VPC                 netdriver.Networking
	CloudWatch          mondriver.Monitoring
	Lambda              sdrv.Serverless
	SQS                 mqdriver.MessageQueue
	RDS                 rdbdriver.RelationalDB
	Redshift            rdbdriver.RelationalDB
	EKS                 eksdriver.EKS
	IAM                 iamdriver.IAM
	ECR                 crdriver.ContainerRegistry
	Bedrock             bedrockdriver.Bedrock
	BedrockAgent        bedrockagentdriver.BedrockAgent
	BedrockAgentRuntime bedrockagentruntimedriver.BedrockAgentRuntime
	SageMaker           sagemakerdriver.Service
	// ECS serves the Amazon ECS JSON 1.1 protocol (X-Amz-Target prefix
	// AmazonEC2ContainerServiceV20141113.) against the ecs driver.
	ECS ecsdriver.ECS

	// VPCLattice serves the AWS VPC Lattice REST-JSON API (path + method
	// routing) against the vpclattice driver.
	VPCLattice vpclatticedriver.VPCLattice

	// WAFv2 serves the AWS WAFv2 JSON 1.1 protocol (X-Amz-Target prefix
	// "AWSWAF_20190729.") against the wafv2 driver.
	WAFv2 wafv2driver.WAFV2

	// EFS serves the AWS EFS REST-JSON API (path + method routing under the
	// /2015-02-01/ version prefix) against the efs driver.
	EFS efsdriver.EFS

	// Batch serves the AWS Batch REST-JSON control plane (verb + operation-path
	// routing under the /v1/ prefix) against the batch driver.
	Batch batchdriver.Batch

	// SESV2 serves the AWS SES v2 REST-JSON API (path + method routing under the
	// /v2/email/ version prefix) against the sesv2 driver.
	SESV2 sesv2driver.SESV2

	// OpenSearch serves the Amazon OpenSearch Service REST-JSON API (path +
	// method routing under the /2021-01-01/ version prefix) against the
	// opensearch driver.
	OpenSearch opensearchdriver.OpenSearch

	// AppSync serves the AWS AppSync control-plane REST-JSON API (verb + path
	// routing under the /v1/ prefix) against the appsync driver.
	AppSync appsyncdriver.AppSync

	// AppFlow serves the AWS AppFlow control-plane REST-JSON API (verb + fixed
	// per-operation root paths, e.g. POST /create-flow) against the appflow
	// driver.
	AppFlow appflowdriver.AppFlow

	// MWAA serves the Amazon MWAA control-plane REST-JSON API (verb + path
	// routing, e.g. PUT /environments/{Name}) against the mwaa driver.
	MWAA mwaadriver.MWAA

	// MQ serves the Amazon MQ control-plane REST-JSON API (verb + path routing
	// under the /v1/ prefix, e.g. POST /v1/brokers) against the mq driver.
	MQ amazonmqdriver.MQ

	// CodeArtifact serves the AWS CodeArtifact control-plane REST-JSON API (verb +
	// path routing under the /v1/ prefix with query-string parameters, e.g.
	// POST /v1/domain?domain=, POST /v1/repository?domain=&repository=) against
	// the codeartifact driver.
	CodeArtifact codeartifactdriver.CodeArtifact

	// Backup serves the AWS Backup control-plane REST-JSON API (verb + path
	// routing at the root, e.g. PUT /backup-vaults/{name}, POST /backup/plans,
	// GET /backup/plans/{id}/versions) against the backup driver.
	Backup backupdriver.Backup

	// FIS serves the AWS Fault Injection Simulator control-plane REST-JSON API
	// (verb + path routing at the root, e.g. POST /experimentTemplates,
	// GET /experimentTemplates/{id}, POST /experiments, DELETE /experiments/{id})
	// against the fis driver.
	FIS fisdriver.FIS

	// Grafana serves the Amazon Managed Grafana control-plane REST-JSON API
	// (verb + path routing, e.g. POST /workspaces) against the grafana driver.
	Grafana grafanadriver.Grafana

	// Scheduler serves the Amazon EventBridge Scheduler control-plane REST-JSON
	// API (verb + path routing, e.g. POST /schedules/{Name}, GET /schedule-groups)
	// against the scheduler driver.
	Scheduler schedulerdriver.Scheduler
	// AOSS serves the Amazon OpenSearch Serverless JSON 1.0 protocol (X-Amz-Target
	// prefix "OpenSearchServerless.") against the aoss driver. Distinct from
	// OpenSearch (provisioned domains), which uses restJson1.
	AOSS aossdriver.AOSS
	// APS serves the Amazon Managed Service for Prometheus control-plane
	// REST-JSON API (verb + path routing, e.g. POST /workspaces) against the aps
	// driver.
	APS apsdriver.APS

	// Kendra serves the Amazon Kendra JSON 1.1 protocol (X-Amz-Target prefix
	// "AWSKendraFrontendService.") against the kendra driver: indexes and the
	// data source connectors that belong to them.
	Kendra kendradriver.Kendra

	// Kafka serves the Amazon MSK REST-JSON API (path + method routing under
	// the /v1/, /api/v2/, and /replication/v1/ version prefixes) against the
	// kafka driver.
	Kafka kafkadriver.Kafka

	// Route53Resolver serves the AWS Route 53 Resolver JSON 1.1 protocol
	// (X-Amz-Target prefix "Route53Resolver.") against the route53resolver driver.
	Route53Resolver route53resolverdriver.Route53Resolver
	// SecretsManager serves the Secrets Manager JSON 1.1 protocol against
	// the secrets driver.
	SecretsManager secretsdriver.Secrets
	// KMS serves the KMS JSON 1.1 protocol against the kms driver.
	KMS kmsdriver.KMS
	// ACM serves the Certificate Manager JSON 1.1 protocol against the acm driver.
	ACM acmdriver.ACM

	// Kinesis serves the Kinesis Data Streams JSON 1.1 protocol against the kinesis driver.
	Kinesis kinesisdriver.Kinesis

	// KinesisVideo serves the Amazon Kinesis Video Streams control-plane REST-JSON
	// API (POST to per-operation action paths, e.g. POST /createStream) against
	// the kinesisvideo driver. Distinct from Kinesis (Data Streams).
	KinesisVideo kinesisvideodriver.KinesisVideo
	// Location serves the Amazon Location Service control-plane REST-JSON API
	// (verb + versioned path, e.g. POST /maps/v0/maps) against the location
	// driver: maps, place indexes, route calculators, geofence collections and
	// trackers plus their tags.
	Location locationdriver.Location
	// CloudFormation serves the CloudFormation query protocol (CreateStack,
	// DescribeStacks, …) against the stack orchestrator.
	CloudFormation cfnsvc.API
	// CloudFront serves the CloudFront REST/XML protocol (2020-05-31) against the
	// cloudfront driver. It must register before the S3 catch-all.
	CloudFront cloudfrontdriver.CloudFront
	// CloudTrail serves the CloudTrail JSON 1.1 protocol (X-Amz-Target prefix
	// "CloudTrail_20131101.") against the cloudtrail driver.
	CloudTrail cloudtraildriver.CloudTrail
	// Glue serves the AWS Glue JSON 1.1 protocol (X-Amz-Target prefix
	// "AWSGlue.") against the glue driver.
	Glue gluedriver.Glue
	// Athena serves the AWS Athena JSON 1.1 protocol (X-Amz-Target prefix
	// "AmazonAthena.") against the athena driver.
	Athena athenadriver.Athena
	// TimestreamWrite serves the Amazon Timestream Write JSON 1.0 protocol
	// (X-Amz-Target prefix "Timestream_20181101.") against the timestreamwrite
	// driver: databases and the tables that belong to them.
	TimestreamWrite timestreamwritedriver.Timestream
	// HealthLake serves the AWS HealthLake JSON 1.0 protocol (X-Amz-Target prefix
	// "HealthLake.") against the healthlake driver: FHIR data stores and their
	// resource tags.
	HealthLake healthlakedriver.HealthLake
	// GlobalAccelerator serves the AWS Global Accelerator JSON 1.1 protocol
	// (X-Amz-Target prefix "GlobalAccelerator_V20180706.") against the
	// globalaccelerator driver: accelerators, listeners, endpoint groups,
	// attributes and tags.
	GlobalAccelerator globalacceleratordriver.GlobalAccelerator
	// AppRunner serves the AWS App Runner JSON 1.0 protocol (X-Amz-Target prefix
	// "AppRunner.") against the apprunner driver: services and their operation
	// history, plus auto scaling configurations, connections, VPC connectors and
	// observability configurations.
	AppRunner apprunnerdriver.AppRunner
	// Transfer serves the AWS Transfer Family JSON 1.1 protocol (X-Amz-Target
	// prefix "TransferService.") against the transfer driver.
	Transfer transferdriver.Transfer
	// Cognito serves the AWS Cognito user-pools JSON 1.1 protocol (X-Amz-Target
	// prefix "AWSCognitoIdentityProviderService.") against the cognito driver.
	Cognito cognitodriver.Cognito
	// Config serves the AWS Config JSON 1.1 protocol (X-Amz-Target prefix
	// "StarlingDoveService.") against the configservice driver.
	Config configservicedriver.Config
	// APIGateway serves the Amazon API Gateway REST API v1 protocol: the
	// restJson1 control plane under /restapis (RestApi/Resource/Method/
	// Integration/Deployment/Stage) plus the execute-api data plane, which routes
	// a request to a deployed API by method+path to its Lambda proxy integration.
	// It must register before the S3 catch-all.
	APIGateway apigatewaydriver.APIGateway
	// APIGatewayV2 serves the Amazon API Gateway v2 (HTTP/WebSocket APIs)
	// REST/JSON control plane rooted at /v2/apis (Api/Route/Integration/Stage).
	// Disjoint from API Gateway REST v1 (/restapis); must register before the S3
	// catch-all.
	APIGatewayV2 apigatewayv2driver.APIGatewayV2
	// GuardDuty serves the Amazon GuardDuty REST-JSON API (path + method routing,
	// no version prefix) against the guardduty driver. It must register before
	// the S3 catch-all (see the GuardDuty handler's Matches doc).
	GuardDuty guarddutydriver.GuardDuty
	// SSM serves the Systems Manager Parameter Store JSON 1.1 protocol against
	// the parameterstore driver.
	SSM ssmdriver.ParameterStore
	// CloudWatchLogs serves the CloudWatch Logs JSON 1.1 protocol against the
	// logging driver.
	CloudWatchLogs logdriver.Logging
	// Route53 serves the Route 53 REST/XML protocol against the dns driver.
	Route53 dnsdriver.DNS
	// ELB serves the Elastic Load Balancing v2 (ALB/NLB) query protocol
	// against the loadbalancer driver.
	ELB lbdriver.LoadBalancer
	// EventBridge serves the EventBridge JSON 1.1 protocol against the eventbus
	// driver.
	EventBridge ebdriver.EventBus
	// ElastiCache serves the ElastiCache query protocol (cluster control plane)
	// against the cache driver.
	ElastiCache cachedriver.Cache
	// Keyspaces serves the Amazon Keyspaces JSON 1.0 protocol (Cassandra
	// control plane) against the keyspaces driver.
	Keyspaces ksdriver.Keyspaces
	// MemoryDB serves the AWS MemoryDB JSON 1.1 protocol (Redis/Valkey cluster
	// control plane) against the memorydb driver.
	MemoryDB mdbdriver.MemoryDB
	// NetworkFirewall serves the AWS Network Firewall JSON 1.0 protocol against
	// the networkfirewall driver.
	NetworkFirewall nfdriver.NetworkFirewall
	// SNS serves the SNS query protocol against the notification driver.
	SNS notifdriver.Notification
	// SFN serves the Step Functions JSON 1.0 protocol (X-Amz-Target prefix
	// "AWSStepFunctions.") against the sfn driver.
	SFN sfndriver.SFN
	// STS serves the AWS STS query protocol (GetCallerIdentity, AssumeRole,
	// GetSessionToken). It has no backing driver; identity is derived from
	// AccountID and Region, so it is gated on this bool. Enable it so SDK code
	// paths that call sts:GetCallerIdentity or sts:AssumeRole on init succeed.
	STS bool
	// EMR serves the Amazon EMR JSON 1.1 protocol (X-Amz-Target prefix
	// "ElasticMapReduce.") against the emr driver.
	EMR emrdriver.EMR
	// ReservedInstances holds the region's EC2 Reserved Instances. Leave nil to
	// leave the Reserved Instance actions unserved.
	ReservedInstances *ec2prov.ReservedInstances
	// SavingsPlans holds the account's Savings Plans, served by the Savings
	// Plans REST-JSON API (path-based operation dispatch, api 2019-06-28) and
	// read by Cost Explorer's Savings Plans coverage and utilization. Leave nil
	// to omit the handler.
	SavingsPlans *spprov.Mock
	// K8sAPI is the shared in-memory Kubernetes data-plane API server. It is
	// shared with azureserver.Drivers.K8sAPI and gcpserver.Drivers.K8sAPI so a
	// kubeconfig issued by any provider's control plane (EKS/AKS/GKE) reaches
	// the same backend. Leave nil to disable Kubernetes data-plane support.
	K8sAPI *kubernetes.APIServer
	// OCM is the Red Hat OpenShift Cluster Manager (ROSA) REST handler. Its
	// paths (/api/clusters_mgmt/, /auth/realms/) are disjoint from every AWS SDK
	// path, so it registers on the AWS server the same way K8sAPI does. Leave
	// nil to disable ROSA/OCM support.
	OCM server.Handler
	// ResourceDiscovery is the cross-service inventory engine. Required to
	// serve Resource Explorer 2 and Resource Groups Tagging API requests.
	// Leave nil to omit both handlers.
	ResourceDiscovery *resourcediscovery.Engine
	// ResourceExplorer holds the region's Resource Explorer views and indexes.
	// The Resource Explorer handler is mounted only when it and
	// ResourceDiscovery are both set.
	ResourceExplorer *rxprov.Mock
	// ServiceQuotas serves the AWS Service Quotas JSON 1.1 protocol (X-Amz-Target
	// prefix "ServiceQuotasV20190624.") against a provider-agnostic quota registry
	// (features/quota). It reports quota values and increase-request history only;
	// it does not enforce quotas against live resource usage. Leave nil to omit the
	// handler.
	ServiceQuotas *quota.Registry
	// CostExplorer is the inventory the Cost Explorer JSON 1.1 handler prices
	// (X-Amz-Target prefix "AWSInsightsIndexService."). A *resourcediscovery.Engine
	// satisfies it; leave nil to omit the handler. The handler has no cost model
	// of its own; it prices this inventory with services/cost + services/pricing.
	CostExplorer cost.Inventory
	AccountID    string
	Region       string
	// EnforceAuth turns on SigV4 request authentication: each incoming request's
	// signature is verified against a registered IAM access key (resolved via the
	// IAM driver) and bad/missing signatures are rejected with 403. Off by
	// default, which accepts any credentials exactly as before. Requires IAM to
	// implement the optional access-key resolver; without it every signed request
	// fails to resolve its key (InvalidClientTokenId).
	//
	// Long-term (AKIA) keys and STS temporary (ASIA) credentials are both
	// verified: ASIA against the secret STS minted for that session (rejected
	// if forged or expired).
	//
	// Every authenticated request is then authorized against the caller's IAM
	// policies, bound to the handler that dispatch will run. Query services
	// (IAM, STS, EC2 and Auto Scaling, RDS, Redshift, ElastiCache, ELBv2, SNS,
	// CloudFormation, CloudWatch) and SageMaker are checked per operation.
	// JSON-RPC services are checked per operation through X-Amz-Target. S3 is
	// checked per operation on the bucket and object ARNs. Lambda is checked per
	// operation on function, version, alias, layer and event source mapping
	// ARNs; Invoke and function URL calls also honor the function's
	// resource-based policy, and a function URL with AuthType NONE is public
	// only when that policy grants public access. Route 53 is checked per
	// operation on hosted zone, health check and change ARNs, with the record
	// set and VPC condition keys; CloudFront per operation on distribution
	// ARNs. Invoking an API Gateway REST method with AWS_IAM authorization needs
	// execute-api:Invoke on the method ARN. The other REST services are checked at service level for now: only a grant covering
	// every action of the service (such as s3:* or AdministratorAccess) lets a
	// request through, so a fine-grained or resource-scoped REST policy fails
	// closed until that service gets per-operation checks. The account root and
	// IAM users with no policies are unrestricted (bootstrap); role sessions are
	// always evaluated on the role's policies. Operations AWS serves without
	// credentials, and the Kubernetes data plane, are not IAM-authorized.
	//
	// AssumeRole is decided by the role's trust policy for the real caller,
	// together with the caller's identity policies, and STS temporary
	// credentials are limited to the STS and IAM calls AWS allows each kind.
	// Signed AssumeRoleWithWebIdentity and AssumeRoleWithSAML are refused,
	// since their token or assertion is not validated.
	EnforceAuth bool
	// Clock is the provider's clock. Under EnforceAuth it drives the SigV4
	// timestamp check, STS temporary-credential expiry and the authorizer's
	// aws:CurrentTime; Cost Explorer's Savings Plans read it too. Nil
	// uses the default clock of config.NewOptions.
	Clock config.Clock
	// STSSessions is a shared STS temporary-credential session store. In a
	// multi-region deployment the region mux constructs ONE store and injects it
	// into every region's Drivers, so an ASIA credential minted via AssumeRole in
	// one region verifies in another; real STS tokens are global. Leave nil (the
	// default, e.g. NewFromProvider) and New creates a per-server store when
	// EnforceAuth is on, as before.
	STSSessions *stssrv.SessionStore
	// Identities resolves the caller of a request and remembers the sessions
	// STS mints. The region mux shares one across regions, like STSSessions,
	// so credentials minted in one region resolve in all of them. Leave nil
	// and New creates one for this server.
	Identities *awsidentity.Resolver
	// ResourceExplorerLister overrides the inventory the Resource Explorer 2
	// handler queries. The region mux sets it to a cross-region aggregator so
	// Search fans out over every live region (the aggregator-index behavior);
	// leave nil to use the per-region ResourceDiscovery engine (the default).
	ResourceExplorerLister resourceexplorer2.ResourceLister
	// ECRServeBlobsDirectly makes the ECR registry answer a blob GET with the
	// bytes (200). The default, like real ECR, is a 307 to a presigned S3 URL.
	ECRServeBlobsDirectly bool
}

// DriversFrom builds a Drivers bundle wiring every service handler to the
// matching mock on p, so a standalone binary can serve a fully-constructed
// provider without hand-mapping each field. STS is enabled (identity is
// derived from AccountID/Region and is safe in standalone). K8sAPI is left
// nil for the caller to inject when a shared cluster is desired.
func DriversFrom(p *awsprovider.Provider) Drivers {
	return Drivers{
		S3:                  p.S3,
		DynamoDB:            p.DynamoDB,
		EC2:                 p.EC2,
		VPC:                 p.VPC,
		CloudWatch:          p.CloudWatch,
		Lambda:              p.Lambda,
		SQS:                 p.SQS,
		RDS:                 p.RDS,
		Redshift:            p.Redshift,
		EKS:                 p.EKS,
		IAM:                 p.IAM,
		ECR:                 p.ECR,
		Bedrock:             p.Bedrock,
		BedrockAgent:        p.BedrockAgent,
		BedrockAgentRuntime: p.BedrockAgentRuntime,
		SageMaker:           p.SageMaker,
		ECS:                 p.ECS,
		VPCLattice:          p.VPCLattice,
		WAFv2:               p.WAFv2,
		EFS:                 p.EFS,
		Batch:               p.Batch,
		SESV2:               p.SESV2,
		OpenSearch:          p.OpenSearch,
		AppSync:             p.AppSync,
		AppFlow:             p.AppFlow,
		MWAA:                p.MWAA,
		MQ:                  p.MQ,
		CodeArtifact:        p.CodeArtifact,
		Backup:              p.Backup,
		FIS:                 p.FIS,
		Grafana:             p.Grafana,
		Scheduler:           p.Scheduler,
		AOSS:                p.AOSS,
		APS:                 p.APS,
		Kendra:              p.Kendra,
		Kafka:               p.Kafka,
		Route53Resolver:     p.Route53Resolver,
		SecretsManager:      p.SecretsManager,
		KMS:                 p.KMS,
		ACM:                 p.ACM,
		Kinesis:             p.Kinesis,
		KinesisVideo:        p.KinesisVideo,
		Location:            p.Location,
		CloudTrail:          p.CloudTrail,
		Glue:                p.Glue,
		Athena:              p.Athena,
		TimestreamWrite:     p.TimestreamWrite,
		HealthLake:          p.HealthLake,
		AppRunner:           p.AppRunner,
		GlobalAccelerator:   p.GlobalAccelerator,
		Transfer:            p.Transfer,
		Cognito:             p.Cognito,
		Config:              p.Config,
		GuardDuty:           p.GuardDuty,
		APIGateway:          p.APIGateway,
		APIGatewayV2:        p.APIGatewayV2,
		CloudFormation:      p.CloudFormation,
		CloudFront:          p.CloudFront,
		SSM:                 p.SSM,
		CloudWatchLogs:      p.CloudWatchLogs,
		Route53:             p.Route53,
		ELB:                 p.ELB,
		EventBridge:         p.EventBridge,
		ElastiCache:         p.ElastiCache,
		Keyspaces:           p.Keyspaces,
		MemoryDB:            p.MemoryDB,
		NetworkFirewall:     p.NetworkFirewall,
		SNS:                 p.SNS,
		SFN:                 p.SFN,
		STS:                 true,
		EMR:                 p.EMR,
		ReservedInstances:   p.EC2.ReservedInstances(),
		SavingsPlans:        p.SavingsPlans,
		K8sAPI:              nil, // injected by the caller when a shared cluster is desired
		ResourceDiscovery:   p.ResourceDiscovery,
		ResourceExplorer:    p.ResourceExplorer,
		CostExplorer:        p.ResourceDiscovery,
		ServiceQuotas:       quota.NewAWSDefaults(p.Clock),
		AccountID:           p.AccountID,
		Region:              p.Region,
		EnforceAuth:         p.EnforceAuth,
		Clock:               p.Clock,
	}
}

// NewFromProvider returns a server serving every service on p, using the
// wiring built by DriversFrom.
func NewFromProvider(p *awsprovider.Provider) *server.Server {
	return New(DriversFrom(p))
}

// New returns a server that speaks the AWS SDK wire protocols for every
// non-nil driver in d. Handlers are listed most-specific-first so the
// dispatch is unambiguous:
//
//   - Keyspaces rpc-v2-cbor matches its own /service/KeyspacesService/ path;
//     CloudWatch then matches any other Smithy-Protocol: rpc-v2-cbor request.
//   - DynamoDB matches on X-Amz-Target header (JSON-RPC).
//   - AWS query-protocol requests (an Action parameter) go to the service
//     named by their SigV4 credential scope, endpoint host, SQS queue URL
//     path or Version (see queryRouter), before any Matches runs. Only a
//     query request that names no service falls back to the query handlers'
//     action-based Matches: RDS first, EC2 last, since EC2 claims any Action.
//     The EC2 handler also serves VPC and Auto Scaling ops since real AWS uses
//     the same query-protocol endpoint for all of them.
//   - Lambda matches on the /2015-03-31/functions path prefix and must
//     register before S3 so its REST URLs aren't swallowed by the catch-all.
//   - K8sAPI matches /k8s/{uid}/..., disjoint from every other AWS path;
//     registered before S3's REST fallback.
//   - S3 is the REST fallback.
//
// keeps the caller API ergonomic (awsserver.New(Drivers{...})).
//
//nolint:gocritic // by-value Drivers for ergonomics.
func New(d Drivers) *server.Server {
	return assemble(d)
}

// assemble builds the AWS server for d. A nil d.Clock (hand-built Drivers)
// becomes the default clock here, the only default; the gate and every
// handler take d.Clock.
//
// When EnforceAuth is on, STS records the temporary credentials it mints in a
// session store so the auth gate can verify signatures made with them (and
// reject expired sessions). Off, the store stays nil and STS returns its fixed
// synthetic credentials unchanged.
//
//nolint:gocritic // by-value Drivers for ergonomics.
func assemble(d Drivers) *server.Server {
	if d.Clock == nil {
		d.Clock = config.NewOptions().Clock
	}

	// Prefer the injected shared session store (multi-region: one store across all
	// regions so ASIA credentials are global). Fall back to a per-server store
	// when auth is on and none was injected: the single-server library path.
	if d.STSSessions == nil && d.EnforceAuth {
		d.STSSessions = stssrv.NewSessionStore(d.Clock)
	}

	hs, sets := handlers(d)

	return newServer(d, hs, sets)
}

// newServer builds the AWS server over hs, in that order, and installs its
// request hooks: the CloudTrail observer, the query router, the region stamp
// and, under EnforceAuth, the auth gate reading time from d.Clock.
//
//nolint:gocritic // by-value Drivers for ergonomics.
func newServer(d Drivers, hs []server.Handler, sets authzSets) *server.Server {
	srv := server.MustNew(server.Gates{Cloud: cloudName}, hs...)

	// When the CloudTrail backend can record events, observe every served
	// request and log a management event so LookupEvents reflects real API
	// activity. This is the one cross-service hook CloudTrail needs.
	if rec, ok := d.CloudTrail.(cloudtraildriver.EventRecorder); ok {
		srv.SetHandlerObserver(func(h server.Handler, r *http.Request) { recordManagementEvent(rec, h, r) })
	}

	// Region awareness always runs; SigV4 authentication is opt-in. Both are
	// pre-dispatch concerns, so they are composed into one hook: the region
	// stamper first rewrites the request context with the caller's region (from
	// the SigV4 credential scope), then the auth gate, when enabled, runs on
	// that rewritten request. The region stamper does not depend on auth being
	// on, and adds no request-path change beyond a context value.
	var authGate func(http.ResponseWriter, *http.Request) (*http.Request, bool)
	if d.EnforceAuth {
		authGate = newAuthGate(&gateConfig{
			iam:       d.IAM,
			scope:     serverScope(&d),
			sessions:  d.STSSessions,
			clock:     d.Clock,
			match:     srv.Match,
			jsonRPC:   sets.jsonRPC,
			authnOnly: sets.authnOnly,
		})
	}

	srv.SetNotImplemented(writeUnknownOperation)
	srv.SetRouter(newQueryRouter(sets.query).route)
	srv.SetPreDispatch(composePreDispatch(newRegionStamp(), authGate))

	return srv
}

// authzSets are the handler sets the server hooks need beyond the handlers'
// own declarations: for the auth gate, which handlers route on X-Amz-Target
// and which IAM does not govern; for the query router, the handler of each
// query API.
type authzSets struct {
	jsonRPC, authnOnly map[server.Handler]bool
	query              map[string]server.Handler
}

// handlers returns the AWS handlers for every non-nil driver in d, in
// dispatch order, with their authzSets.
//
//nolint:gocritic,gocyclo,funlen,gocognit // by-value Drivers for ergonomics; one if-per-driver dispatch grows with the bundle.
func handlers(d Drivers) ([]server.Handler, authzSets) {
	var hs []server.Handler

	// STS records the sessions it mints here; EKS reads the cluster creator and
	// SQS the message SenderId from it, so all of them see the caller the same
	// way.
	identities := d.Identities
	if identities == nil {
		identities = awsidentity.New(d.AccountID, d.IAM)
	}

	// The auth gate reads X-Amz-Target only for the handlers registered
	// through rpc, which route on that header.
	jsonRPC := map[server.Handler]bool{}
	rpc := func(h server.Handler) server.Handler {
		jsonRPC[h] = true

		return h
	}

	// The query router sends a query request to the handler registered here
	// for the API it names.
	queryHandlers := map[string]server.Handler{}
	query := func(h server.Handler, apis ...string) server.Handler {
		for _, api := range apis {
			queryHandlers[api] = h
		}

		return h
	}

	// ROSA/OCM (Red Hat OpenShift Cluster Manager) is registered FIRST so its
	// specific path match (/api/clusters_mgmt/, /auth/realms/.../token) wins over
	// the AWS Query handlers: several of them claim any form-encoded POST and
	// would otherwise answer the OCM SSO token request with InvalidAction.
	if d.OCM != nil {
		hs = append(hs, d.OCM)
	}

	// HTTP API invocations come before the REST data plane: the v2 handler claims
	// an execute-api Host only when its API id belongs to API Gateway v2, so REST
	// API invocations and unknown ids still reach the v1 handler below.
	if d.APIGatewayV2 != nil {
		hs = append(hs, apigatewayv2srv.NewDataPlane(d.APIGatewayV2))
	}

	// API Gateway invocations (an execute-api Host, a /_user_request_/ path or a
	// registered custom domain) go first: their request bodies are the caller's own
	// (often application/x-www-form-urlencoded), which the query-protocol handlers
	// below would otherwise claim by content type and reject as InvalidAction.
	if d.APIGateway != nil {
		hs = append(hs, &apigatewaysrv.DataPlane{Handler: apigatewaysrv.NewDataPlane(d.APIGateway)})
	}

	// The ECR registry v2 data plane (docker push/pull) routes on /v2/<name>/
	// {manifests,blobs,tags/list} paths with a valid repository name and no
	// X-Amz-Target. It registers after the API Gateway invocation data planes (an
	// execute-api Host carries the caller's own paths) and ahead of the API
	// Gateway v2 control plane, SES v2 and the S3 fallback. A caller-chosen name
	// can give their requests a registry shape (an SES configuration set or a
	// stage named "manifests", an S3 key like v2/app/manifests/latest), so
	// DataPlane.Matches declines requests signed for another service, S3
	// virtual-hosted and execute-api Hosts, and the /v2/apis and /v2/email roots.
	if d.ECR != nil {
		if dp, ok := ecr.NewDataPlane(d.ECR, ecr.WithBlobRedirect(!d.ECRServeBlobsDirectly)); ok {
			hs = append(hs, dp)
		}
	}

	// bedrock-agent-runtime shares the /agents, /knowledgebases, /flows and
	// /tags roots with the bedrock-agent control plane (and /tags with EKS) but
	// matches only its own path shapes and methods. It registers here, before
	// the query-protocol handlers, because the SDK and curl may send its JSON
	// bodies with a form Content-Type the query handlers would otherwise claim
	// and reject as InvalidAction; and before the control plane, EKS and S3.
	if d.BedrockAgentRuntime != nil {
		hs = append(hs, bedrockagentruntime.New(d.BedrockAgentRuntime))
	}

	// Keyspaces rpc-v2-cbor (aws-sdk-go-v2/service/keyspaces v1.37.0+, so
	// hashicorp/aws 6.69+) matches only /service/KeyspacesService/operation/*.
	// It registers before CloudWatch, which claims every other rpc-v2-cbor
	// request under /service/. The AWS JSON 1.0 handler registers below.
	if d.Keyspaces != nil {
		hs = append(hs, keyspacessrv.NewCBOR(d.Keyspaces))
	}

	if d.CloudWatch != nil {
		// The VPC driver optionally supplies derived AWS/IPAM metrics; surface
		// them through CloudWatch when it implements the capability.
		ipamMetrics, _ := d.VPC.(netdriver.IPAMMetrics)
		cw := cloudwatch.New(d.CloudWatch)
		cw.SetIPAMMetrics(ipamMetrics)
		hs = append(hs, query(cw, queryCloudWatch))
	}

	// DynamoDB, DynamoDB Streams and SQS route on X-Amz-Target but name their
	// own IAM checks with resource ARNs (Resolvers), so they skip rpc.
	if d.DynamoDB != nil {
		hs = append(hs, dynamodb.New(d.DynamoDB))
		// DynamoDB Streams shares the DynamoDB host but uses the disjoint
		// X-Amz-Target prefix DynamoDBStreams_20120810.* (vs DynamoDB_20120810.*
		// and AmazonSQS.*), so its Matches predicate never collides.
		hs = append(hs, dynamodb.NewStreams(d.DynamoDB))
	}

	// SQS shares the X-Amz-Target header with DynamoDB but uses a different
	// prefix (AmazonSQS.* vs DynamoDB_20120810.*); their Matches predicates
	// are mutually exclusive. Its query protocol requests come through the
	// query router.
	if d.SQS != nil {
		sqsHandler := sqs.New(d.SQS)
		sqsHandler.SetIdentities(identities)
		hs = append(hs, query(sqsHandler, querySQS))
	}

	// Resource Groups Tagging API: X-Amz-Target prefix
	// ResourceGroupsTaggingAPI_20170126.*, disjoint from DynamoDB/SQS.
	if d.ResourceDiscovery != nil {
		hs = append(hs, rpc(resourcegroupstaggingapi.New(d.ResourceDiscovery)))
	}

	// RDS must be registered before EC2: both speak AWS query-protocol on
	// POST + form-encoded bodies, and Server matches in registration order.
	// RDS's Matches is action-specific, so a request bound for EC2 will fall
	// through to the EC2 handler unchanged.
	if d.RDS != nil {
		hs = append(hs, query(rds.New(d.RDS), queryRDS))
	}

	// ElastiCache is another AWS query-protocol handler; register before the
	// IAM and EC2 handlers. Its own actions are disjoint from theirs, and the
	// verbs it shares (CreateUser/DeleteUser with IAM, snapshots with EC2) are
	// claimed only for requests signed for elasticache, so no shadowing occurs.
	if d.ElastiCache != nil {
		hs = append(hs, query(elasticache.New(d.ElastiCache), queryElastiCache))
	}

	// IAM also speaks AWS query-protocol; its action set is disjoint from
	// RDS, Redshift, and EC2. Registered before EC2 for the same reason.
	if d.IAM != nil {
		hs = append(hs, query(iam.New(d.IAM, d.AccountID), queryIAM))
	}

	if d.ECR != nil {
		hs = append(hs, rpc(ecr.New(d.ECR)))
	}

	// Secrets Manager matches the X-Amz-Target prefix "secretsmanager.",
	// disjoint from DynamoDB, SQS, ECR, SageMaker, and the tagging API.
	if d.SecretsManager != nil {
		hs = append(hs, rpc(secretsmanagersrv.New(d.SecretsManager)))
	}

	// KMS matches the X-Amz-Target prefix "TrentService.", disjoint from
	// DynamoDB, SQS, ECR, SageMaker, Secrets Manager, and the tagging API.
	if d.KMS != nil {
		hs = append(hs, rpc(kmssrv.New(d.KMS)))
	}

	// ACM matches the X-Amz-Target prefix "CertificateManager.", disjoint
	// from the other JSON 1.1 services.
	if d.ACM != nil {
		hs = append(hs, rpc(acmsrv.New(d.ACM)))
	}

	// Step Functions matches the X-Amz-Target prefix "AWSStepFunctions.",
	// disjoint from every other JSON-RPC service, so registration order is free.
	if d.SFN != nil {
		hs = append(hs, rpc(sfnsrv.New(d.SFN)))
	}

	// Kinesis matches the X-Amz-Target prefix "Kinesis_20131202.", disjoint
	// from the other JSON 1.1 services, so registration order is unconstrained.
	if d.Kinesis != nil {
		hs = append(hs, rpc(kinesissrv.New(d.Kinesis)))
	}

	// CloudTrail matches the X-Amz-Target prefix "CloudTrail_20131101.",
	// disjoint from the other JSON 1.1 services, so registration order is free.
	if d.CloudTrail != nil {
		hs = append(hs, rpc(cloudtrailsrv.New(d.CloudTrail)))
	}

	// Glue matches the X-Amz-Target prefix "AWSGlue.", disjoint from the other
	// JSON 1.1 services, so registration order is unconstrained.
	if d.Glue != nil {
		hs = append(hs, rpc(gluesrv.New(d.Glue)))
	}

	// AOSS (OpenSearch Serverless) matches the X-Amz-Target prefix
	// "OpenSearchServerless.", disjoint from the other JSON-RPC services, so
	// registration order is unconstrained.
	if d.AOSS != nil {
		hs = append(hs, rpc(aosssrv.New(d.AOSS)))
	}

	// Kendra matches the X-Amz-Target prefix "AWSKendraFrontendService.",
	// disjoint from the other JSON 1.1 services, so registration order is
	// unconstrained.
	if d.Kendra != nil {
		hs = append(hs, rpc(kendrasrv.New(d.Kendra)))
	}

	// Athena matches the X-Amz-Target prefix "AmazonAthena.", disjoint from the
	// other JSON 1.1 services, so registration order is unconstrained.
	if d.Athena != nil {
		hs = append(hs, rpc(athenasrv.New(d.Athena)))
	}

	// TimestreamWrite matches the X-Amz-Target prefix "Timestream_20181101.",
	// disjoint from the other JSON-RPC services, so registration order is
	// unconstrained.
	if d.TimestreamWrite != nil {
		hs = append(hs, rpc(timestreamwritesrv.New(d.TimestreamWrite)))
	}

	// HealthLake matches the X-Amz-Target prefix "HealthLake.", disjoint from
	// the other JSON-RPC services, so registration order is unconstrained.
	if d.HealthLake != nil {
		hs = append(hs, rpc(healthlakesrv.New(d.HealthLake)))
	}

	// GlobalAccelerator matches the X-Amz-Target prefix
	// "GlobalAccelerator_V20180706.", disjoint from the other JSON-RPC targets.
	if d.GlobalAccelerator != nil {
		hs = append(hs, rpc(globalacceleratorsrv.New(d.GlobalAccelerator)))
	}

	// AppRunner matches the X-Amz-Target prefix "AppRunner.", disjoint from the
	// other JSON-RPC services, so registration order is unconstrained.
	if d.AppRunner != nil {
		hs = append(hs, rpc(apprunnersrv.New(d.AppRunner)))
	}

	// Transfer matches the X-Amz-Target prefix "TransferService.", disjoint from
	// the other JSON 1.1 services, so registration order is unconstrained.
	if d.Transfer != nil {
		hs = append(hs, rpc(transfersrv.New(d.Transfer)))
	}

	// Cognito matches the X-Amz-Target prefix
	// "AWSCognitoIdentityProviderService.", disjoint from the other JSON 1.1
	// services, so registration order is unconstrained.
	if d.Cognito != nil {
		hs = append(hs, rpc(cognitosrv.New(d.Cognito)))

		// The pool's GET /{poolId}/.well-known/* documents must register before
		// S3, the permissive REST fallback that would otherwise claim the path.
		if keys, ok := d.Cognito.(cognitodriver.KeySetProvider); ok {
			hs = append(hs, cognitosrv.NewWellKnown(keys))
		}
	}

	// AWS Config matches the X-Amz-Target prefix "StarlingDoveService.",
	// disjoint from the other JSON 1.1 services, so registration order is free.
	if d.Config != nil {
		hs = append(hs, rpc(configservicesrv.New(d.Config, d.AccountID, d.Region)))
	}

	// WAFv2 matches the X-Amz-Target prefix "AWSWAF_20190729.", disjoint from
	// the other JSON 1.1 services, so registration order is unconstrained.
	if d.WAFv2 != nil {
		hs = append(hs, rpc(wafv2srv.New(d.WAFv2)))
	}

	// Cost Explorer matches the X-Amz-Target prefix "AWSInsightsIndexService.",
	// disjoint from the other JSON 1.1 services, so registration order is free.
	// Cost Explorer's Savings Plans coverage/utilization operations read the
	// account's plans.
	if d.CostExplorer != nil {
		var ceOpts []costexplorersrv.Option
		if d.SavingsPlans != nil {
			ceOpts = append(ceOpts, costexplorersrv.WithSavingsPlans(d.SavingsPlans, d.AccountID, d.Clock))
		}

		hs = append(hs, rpc(costexplorersrv.New(d.CostExplorer, ceOpts...)))
	}

	// Service Quotas matches the X-Amz-Target prefix "ServiceQuotasV20190624.",
	// disjoint from the other JSON 1.1 services, so registration order is free.
	if d.ServiceQuotas != nil {
		hs = append(hs, rpc(servicequotassrv.New(d.ServiceQuotas, d.AccountID, d.Region)))
	}

	// EMR matches the X-Amz-Target prefix "ElasticMapReduce.", disjoint from the
	// other JSON 1.1 services, so registration order is free.
	if d.EMR != nil {
		hs = append(hs, rpc(emrsrv.NewWithDriver(d.EMR)))
	}

	// Kinesis Video Streams is a REST-JSON service dispatched on POST to
	// per-operation action paths (e.g. POST /createStream, /describeStream,
	// /createSignalingChannel). Its stream and channel paths are unique, but its
	// resource-level tagging paths (/TagResource, /UntagResource,
	// /ListTagsForResource) are also claimed by Savings Plans, so its Matches
	// scopes those three to a Kinesis Video (:kinesisvideo:) ARN in the request
	// body; it must therefore register before Savings Plans (a non-Kinesis-Video
	// ARN falls through to it) and before S3's permissive REST fallback.
	if d.KinesisVideo != nil {
		hs = append(hs, kinesisvideosrv.New(d.KinesisVideo))
	}

	// Location is a REST-JSON service dispatched on verb + versioned path (e.g.
	// POST /maps/v0/maps, GET /maps/v0/maps/{MapName}, POST
	// /geofencing/v0/collections). Its versioned roots (/maps/v0/, /places/v0/,
	// /routes/v0/, /geofencing/v0/, /tracking/v0/) are unique to Location, but its
	// resource-level tagging path (/tags/{ResourceArn}) is shared, so its Matches
	// scopes that path to a Location (:geo:) ARN; it must register before S3's
	// permissive REST fallback.
	if d.Location != nil {
		hs = append(hs, locationsrv.New(d.Location))
	}

	// Savings Plans is a REST-JSON service dispatched on POST /{OperationName}
	// (e.g. /DescribeSavingsPlans). Its exact-path set is disjoint from every
	// bucket path, but it must register before S3's permissive REST fallback so
	// its operation paths aren't swallowed.
	if d.SavingsPlans != nil {
		hs = append(hs, savingsplanssrv.New(d.SavingsPlans))
	}

	// ECS matches the X-Amz-Target prefix "AmazonEC2ContainerServiceV20141113.",
	// which is disjoint from DynamoDB, SQS, ECR, SageMaker, Secrets Manager, SSM,
	// EventBridge, and the tagging API, so registration order is unconstrained.
	if d.ECS != nil {
		hs = append(hs, rpc(ecssrv.New(d.ECS)))
	}

	// VPC Lattice is a REST/JSON service rooted at path prefixes like
	// /servicenetworks, /services, /targetgroups; its Matches predicate gates on
	// method+shape and must run before the S3 catch-all.
	if d.VPCLattice != nil {
		hs = append(hs, vpclatticesrv.New(d.VPCLattice))
	}

	// EFS uses REST-JSON path routing under the /2015-02-01/ version prefix; its
	// Matches predicate gates on that prefix, so it must run before the S3
	// catch-all (no real bucket path begins with /2015-02-01/).
	if d.EFS != nil {
		hs = append(hs, efssrv.New(d.EFS))
	}

	// Batch uses REST-JSON verb + operation-path routing under the /v1/ prefix;
	// its Matches predicate gates on that prefix plus a known Batch operation
	// segment, so it must run before the S3 catch-all. The /v1/tags/{arn} path is
	// shared with MSK, so Batch's Matches claims it only for batch ARNs (see
	// batch.Handler.Matches) and a kafka ARN falls through to the Kafka handler.
	if d.Batch != nil {
		hs = append(hs, batchsrv.New(d.Batch))
	}

	// SES v2 uses REST-JSON path routing under the /v2/email/ version prefix; its
	// Matches predicate gates on that prefix, so it must run before the S3
	// catch-all (no real bucket path begins with /v2/email/).
	if d.SESV2 != nil {
		hs = append(hs, sesv2srv.New(d.SESV2))
	}

	// OpenSearch uses REST-JSON path routing under the /2021-01-01/ version
	// prefix; its Matches predicate gates on that prefix, so it must run before
	// the S3 catch-all (no real bucket path begins with /2021-01-01/).
	if d.OpenSearch != nil {
		hs = append(hs, opensearchsrv.New(d.OpenSearch))
	}

	// AppSync uses REST-JSON verb+path routing under the /v1/ prefix. Its
	// Matches claims /v1/apis paths and /v1/tags paths carrying an AppSync ARN,
	// so it must run before the S3 catch-all and before the MSK handler (which
	// also uses /v1/ and claims /v1/tags for any ARN) so AppSync tag ops are not
	// shadowed. It is disjoint from Batch (distinct operation-name roots).
	if d.AppSync != nil {
		hs = append(hs, appsyncsrv.New(d.AppSync))
	}

	// AppFlow uses REST-JSON verb + fixed per-operation root paths (e.g.
	// POST /create-flow) and /tags paths carrying an AppFlow ARN, so its Matches
	// claims only those exact paths and must run before the S3 catch-all.
	if d.AppFlow != nil {
		hs = append(hs, appflowsrv.New(d.AppFlow))
	}

	// MWAA uses REST-JSON verb + path routing at the root (e.g.
	// PUT /environments/{Name}, GET /environments, POST /tags/{arn}). Its
	// Matches claims the /environments tree, the /clitoken and /webtoken token
	// paths, and /tags paths carrying an MWAA (:airflow:) ARN, so it must run
	// before the S3 catch-all and is disjoint from the other /tags claimants
	// (AppFlow, AppSync, Batch, Kafka), which scope their claims to their own
	// ARN markers.
	if d.MWAA != nil {
		hs = append(hs, mwaasrv.New(d.MWAA))
	}

	// MQ (Amazon MQ) uses REST-JSON verb + path routing under the /v1/ prefix
	// (e.g. POST /v1/brokers, GET /v1/brokers/{brokerId}, POST /v1/configurations).
	// Its Matches claims the /v1/brokers and /v1/configurations trees and /v1/tags
	// paths carrying an MQ (:mq:) ARN, so it must run before the S3 catch-all and
	// is disjoint from the other /v1/tags claimants (Batch, AppSync, Kafka), which
	// scope their claims to their own ARN markers. The /v1/brokers and
	// /v1/configurations roots are distinct from Batch's operation-name roots,
	// AppSync's /v1/apis and Kafka's /v1/clusters, so it shadows none of them.
	if d.MQ != nil {
		hs = append(hs, mqsrv.New(d.MQ))
	}

	// CodeArtifact uses REST-JSON verb + path routing under the /v1/ prefix with
	// the resource identity in the QUERY STRING (e.g. POST /v1/domain?domain=,
	// GET /v1/repository?domain=&repository=, POST /v1/repositories). Its Matches
	// claims the /v1/domain(s) and /v1/repository(ies) trees, distinct from the
	// other /v1/ claimants (MQ's /v1/brokers, AppSync's /v1/apis, Kafka's
	// /v1/clusters), and the shared /v1/tag, /v1/tags and /v1/untag roots only
	// when their ?resourceArn= names a CodeArtifact (:codeartifact:) ARN, so it
	// must run before the S3 catch-all and shadows none of them. CodeArtifact's
	// /v1/tags carries no path segment (it takes ?resourceArn=), unlike the
	// /v1/tags/{arn} path style of MQ, Batch, AppSync and Kafka.
	if d.CodeArtifact != nil {
		hs = append(hs, codeartifactsrv.New(d.CodeArtifact))
	}

	// Backup (AWS Backup) uses REST-JSON verb + path routing at the root (e.g.
	// PUT /backup-vaults/{name}, POST /backup/plans, GET /backup/plans/{id}). Its
	// Matches claims the /backup-vaults and /backup/plans trees (distinctive to
	// AWS Backup) and the shared /tags and /untag paths only when the ARN names a
	// Backup (:backup:) resource, so it must run before the S3 catch-all and is
	// disjoint from the other /tags claimants (FIS, Grafana, Scheduler, APS, ...),
	// which scope their claims to their own ARN markers.
	if d.Backup != nil {
		hs = append(hs, backupsrv.New(d.Backup))
	}

	// FIS (Fault Injection Simulator) uses REST-JSON verb + path routing at the
	// root (e.g. POST /experimentTemplates, GET /experimentTemplates/{id},
	// POST /experiments, DELETE /experiments/{id}, POST /tags/{arn}). Its Matches
	// claims the /experimentTemplates and /experiments trees, distinct from the
	// other root claimants (Grafana's /workspaces), and the shared /tags paths
	// only when the ARN names a FIS (:fis:) resource, so it must run before the S3
	// catch-all and is disjoint from the other /tags claimants, which scope their
	// claims to their own ARN markers.
	if d.FIS != nil {
		hs = append(hs, fissrv.New(d.FIS))
	}

	// Grafana (Amazon Managed Grafana) uses REST-JSON verb + path routing at the
	// root (e.g. POST /workspaces, GET /workspaces/{id},
	// PUT /workspaces/{id}/configuration, POST /tags/{arn}). Its Matches claims
	// the /workspaces tree and /tags paths carrying a Grafana (:grafana:) ARN, so
	// it must run before the S3 catch-all and is disjoint from the other /tags
	// claimants (AppFlow, AppSync, Batch, Kafka, MWAA), which scope their claims
	// to their own ARN markers.
	if d.Grafana != nil {
		hs = append(hs, grafanasrv.New(d.Grafana))
	}

	// Scheduler (Amazon EventBridge Scheduler) uses REST-JSON verb + path routing
	// at the root (e.g. POST /schedules/{Name}, GET /schedules/{Name}?groupName=,
	// GET /schedule-groups, POST /tags/{arn}). Its Matches claims the /schedules
	// and /schedule-groups trees (unique among the registered handlers) and /tags
	// paths carrying a Scheduler (:scheduler:) ARN, so it must run before the S3
	// catch-all and is disjoint from the other /tags claimants (AppFlow, MWAA,
	// AppSync, Batch, Kafka, Grafana, APS), which scope their claims to their own
	// ARN markers.
	if d.Scheduler != nil {
		hs = append(hs, schedulersrv.New(d.Scheduler))
	}

	// APS (Amazon Managed Service for Prometheus) uses REST-JSON verb + path
	// routing at the root (e.g. POST /workspaces, GET /workspaces/{id}, PUT
	// /workspaces/{id}/rulegroupsnamespaces/{name}). Its Matches claims the
	// /workspaces tree and /tags paths carrying an APS (:aps:) ARN, so it must
	// run before the S3 catch-all and is disjoint from the other /tags claimants
	// (AppFlow, MWAA, AppSync, Batch, Kafka), which scope their claims to their
	// own ARN markers.
	if d.APS != nil {
		hs = append(hs, apssrv.New(d.APS))
	}

	// MSK (Kafka) uses REST-JSON path routing under the /v1/, /api/v2/, and
	// /replication/v1/ version prefixes; its Matches predicate gates on those
	// prefixes plus a known MSK collection root, so it must run before the S3
	// catch-all. A bucket literally named "v1"/"api"/"replication" whose first
	// key segment collided with an MSK root would be shadowed (documented
	// limitation); such bucket names are not used by real workloads.
	if d.Kafka != nil {
		hs = append(hs, kafkasrv.New(d.Kafka))
	}

	// Route53Resolver matches the X-Amz-Target prefix "Route53Resolver.",
	// disjoint from the other JSON 1.1 services, so registration order is free.
	if d.Route53Resolver != nil {
		hs = append(hs, rpc(route53resolversrv.New(d.Route53Resolver)))
	}

	// SSM Parameter Store matches the X-Amz-Target prefix "AmazonSSM.",
	// disjoint from DynamoDB, SQS, ECR, SageMaker, Secrets Manager, EventBridge,
	// CloudWatch Logs, and the tagging API.
	if d.SSM != nil {
		hs = append(hs, rpc(ssmsrv.New(d.SSM)))
	}

	// EventBridge matches the X-Amz-Target prefix "AWSEvents.", disjoint from
	// DynamoDB, SQS, ECR, SageMaker, Secrets Manager, and the tagging API.
	if d.EventBridge != nil {
		hs = append(hs, rpc(eventbridge.New(d.EventBridge, d.AccountID, d.Region)))
	}

	// CloudWatch Logs matches the X-Amz-Target prefix "Logs_20140328.",
	// disjoint from DynamoDB, SQS, Secrets Manager, ECR, SageMaker, and the
	// tagging API, so registration order relative to them is unconstrained.
	if d.CloudWatchLogs != nil {
		hs = append(hs, rpc(cloudwatchlogssrv.New(d.CloudWatchLogs)))
	}

	// Redshift sits with the other query-protocol handlers before the EC2
	// catch-all. Its action set (CreateCluster, DescribeClusters, …) is
	// disjoint from RDS's (CreateDBInstance, …), from IAM's (CreateUser, …),
	// and from EC2's (RunInstances, …), so no shadowing occurs.
	if d.Redshift != nil {
		hs = append(hs, query(redshift.New(d.Redshift), queryRedshift))
	}

	// ELBv2 also speaks AWS query-protocol; its action set (CreateLoadBalancer,
	// CreateTargetGroup, CreateListener, RegisterTargets, …) is disjoint from
	// RDS, IAM, Redshift, and EC2. It must register before the EC2 catch-all so
	// the EC2 handler doesn't claim ELBv2 form bodies first.
	if d.ELB != nil {
		hs = append(hs, query(elbv2.New(d.ELB), queryELBv2))
	}

	// MemoryDB speaks AWS JSON 1.1 and matches on the "AmazonMemoryDB." target
	// prefix, so its dispatch is disjoint from every query-protocol handler and
	// registration order relative to the EC2 catch-all does not matter.
	if d.MemoryDB != nil {
		hs = append(hs, rpc(memorydbsrv.New(d.MemoryDB)))
	}

	// Network Firewall speaks AWS JSON 1.0 and matches on the
	// "NetworkFirewall_20201112." target prefix, so its dispatch is disjoint
	// from every other handler.
	if d.NetworkFirewall != nil {
		hs = append(hs, rpc(networkfirewallsrv.New(d.NetworkFirewall)))
	}

	// Keyspaces speaks AWS JSON 1.0 and matches on the "KeyspacesService." target
	// prefix, so its dispatch is disjoint from every other handler.
	if d.Keyspaces != nil {
		hs = append(hs, rpc(keyspacessrv.New(d.Keyspaces)))
	}

	// SNS also speaks the AWS query protocol; its action set (CreateTopic,
	// Subscribe, Publish, …) is disjoint from RDS, Redshift, IAM, and EC2, so
	// no shadowing occurs. Registered before the EC2 catch-all.
	if d.SNS != nil {
		hs = append(hs, query(sns.New(d.SNS), querySNS))
	}

	// CloudFormation also speaks the AWS query protocol; its action set
	// (CreateStack, DescribeStacks, …) is disjoint from RDS, Redshift, IAM, SNS,
	// and EC2, so no shadowing occurs. Registered before the EC2 catch-all.
	if d.CloudFormation != nil {
		hs = append(hs, query(cloudformationsrv.New(d.CloudFormation), queryCloudFormation))
	}

	// STS also speaks the AWS query protocol; its action set (GetCallerIdentity,
	// AssumeRole, GetSessionToken) is disjoint from RDS, Redshift, IAM, ELBv2,
	// ElastiCache, SNS, and EC2, so no shadowing occurs. It has no driver, so
	// it's gated on the STS bool. Registered before the EC2 catch-all.
	if d.STS {
		// Pass the IAM driver so AssumeRole can enforce the target role's trust
		// policy and existence. d.IAM may be nil (standalone STS-only), in which
		// case AssumeRole stays permissive.
		stsHandler := stssrv.New(d.AccountID, d.Region, d.IAM)
		stsHandler.SetIdentities(identities)

		if d.STSSessions != nil {
			stsHandler.SetSessions(d.STSSessions)
		}

		hs = append(hs, query(stsHandler, querySTS))
	}

	if d.EC2 != nil || d.VPC != nil {
		// The Reserved Instance actions read and write the region's provider
		// store (d.ReservedInstances). Its purchased reservations also implement
		// cost.Commitments: union them with the Savings Plans source via
		// cost.Combine for the CE reservation coverage/utilization consumer.
		hs = append(hs, query(ec2.New(d.EC2, d.VPC, d.AccountID, ec2.WithReservedInstances(d.ReservedInstances)),
			queryEC2, queryAutoScaling))
	}

	if d.Lambda != nil {
		var lambdaOpts []lambda.Option
		if d.S3 != nil {
			// Let CreateFunction fetch an S3-sourced deployment package
			// (Code.S3Bucket/S3Key) from the in-process S3 backend so real
			// code runs instead of the echo stub.
			lambdaOpts = append(lambdaOpts, lambda.WithObjectStore(d.S3))
		}

		lambdaOpts = append(lambdaOpts, lambda.WithEnforceAuth(d.EnforceAuth), lambda.WithScope(d.AccountID, d.Region))

		hs = append(hs, lambda.New(d.Lambda, lambdaOpts...))
	}

	// EKS is a REST/JSON service rooted at /clusters. It must register
	// GuardDuty uses REST-JSON path + method routing with NO version prefix, so
	// its Matches predicate gates on the first path segment being a known
	// GuardDuty root (detector, admin, invitation, tags, malware-scan,
	// malware-scans, malware-protection-plan, object-malware-scan, organization).
	// It MUST register before S3's permissive REST catch-all. It also registers
	// before EKS because both use the shared /tags/{ResourceArn} REST path and
	// EKS's Matches claims every /tags request; the GuardDuty handler only claims
	// that path for GuardDuty ARNs, so EKS (and other services') tag requests
	// fall through to their own handlers.
	if d.GuardDuty != nil {
		hs = append(hs, guarddutysrv.New(d.GuardDuty))
	}

	// API Gateway REST v1: the restJson1 control plane roots at /restapis and the
	// data plane matches either a "{apiId}.execute-api.<...>" Host or a
	// /restapis/{id}/{stage}/_user_request_/... path. Both are disjoint from the
	// Lambda control plane (/2015-03-31/functions) and must register before S3's
	// permissive REST fallback, which would otherwise claim /restapis.
	if d.APIGateway != nil {
		hs = append(hs, apigatewaysrv.New(d.APIGateway))
	}

	// API Gateway v2 (HTTP/WebSocket APIs): the restJson1 control plane roots at
	// /v2/apis (Api/Route/Integration/Stage). Its /v2/apis prefix is disjoint
	// from API Gateway REST v1's /restapis, so it never shadows v1; it must
	// register before S3's permissive REST fallback, which would otherwise claim
	// /v2/apis as a bucket path.
	if d.APIGatewayV2 != nil {
		hs = append(hs, apigatewayv2srv.New(d.APIGatewayV2))
	}

	// bedrock-agent control plane: agents, knowledge bases, data sources, flows,
	// prompts. REST/JSON rooted at /agents, /knowledgebases, /flows, /prompts,
	// plus the shared /tags/{resourceArn} path for bedrock-agent ARNs only. It
	// registers before EKS, whose Matches claims every /tags request, and
	// before S3's permissive REST fallback.
	if d.BedrockAgent != nil {
		hs = append(hs, bedrockagent.New(d.BedrockAgent))
	}

	// Resource Explorer 2 uses REST-JSON with fixed top-level paths
	// (/CreateView, /Search, etc.) plus the shared /tags/{ResourceArn} path for
	// its own ARNs. Must register before S3's catch-all and before EKS, whose
	// Matches claims every /tags request.
	if d.ResourceDiscovery != nil && d.ResourceExplorer != nil {
		// Prefer the cross-region aggregator when the mux injected one (so Search
		// spans every live region); otherwise query the per-region engine.
		var rxLister resourceexplorer2.ResourceLister = d.ResourceDiscovery
		if d.ResourceExplorerLister != nil {
			rxLister = d.ResourceExplorerLister
		}

		hs = append(hs, resourceexplorer2.New(rxLister, d.ResourceExplorer, d.AccountID))
	}

	// before S3 because S3 is the permissive REST fallback that would
	// otherwise claim the same path. EKS's Matches predicate is rooted
	// at /clusters specifically so it doesn't shadow other REST URLs.
	if d.EKS != nil {
		eksHandler := eks.New(d.EKS)
		eksHandler.SetIdentities(identities)
		hs = append(hs, eksHandler)
	}

	// Bedrock is a REST/JSON service rooted at /foundation-models,
	// /model-customization-jobs, /custom-models, and /model/{id}/{invoke,
	// converse}. It must register before S3 because S3 is the permissive
	// REST fallback that would otherwise claim those paths.
	if d.Bedrock != nil {
		hs = append(hs, bedrock.New(d.Bedrock))
	}

	// SageMaker control plane matches the X-Amz-Target prefix "SageMaker."
	// (disjoint from DynamoDB/SQS/Resource-Groups-Tagging), and the runtime
	// matches /endpoints/{name}/invocations. The runtime path must register
	// before S3's permissive REST fallback.
	if d.SageMaker != nil {
		hs = append(hs, sagemakersrv.New(d.SageMaker))
	}

	// Kubernetes data-plane API. Matches /k8s/{uid}/..., disjoint from
	// every other AWS path. Registered before S3's REST fallback.
	authnOnly := map[server.Handler]bool{}

	if d.K8sAPI != nil {
		// The Kubernetes data plane is governed by Kubernetes RBAC, not IAM.
		k8sHandler := k8sserver.New(d.K8sAPI)
		hs = append(hs, k8sHandler)

		authnOnly[k8sHandler] = true
	}

	// Route 53 is a REST/XML service rooted at /2013-04-01/hostedzone, its own
	// path space, disjoint from every other AWS handler. It must register
	// before S3 because S3 is the permissive REST fallback that would otherwise
	// claim those paths.
	if d.Route53 != nil {
		hs = append(hs, route53.New(d.Route53))
	}

	// CloudFront is a REST/XML service rooted at /2020-05-31/distribution and
	// /2020-05-31/tagging, its own path space, disjoint from every other AWS
	// handler. It must register before S3 because S3 is the permissive REST
	// fallback that would otherwise claim those paths.
	if d.CloudFront != nil {
		hs = append(hs, cloudfrontsrv.New(d.CloudFront, cloudfrontsrv.WithAccount(d.AccountID)))
	}

	if d.S3 != nil {
		// S3 Control tagging shares the bucket driver. Its /v20180820/tags/
		// paths would otherwise be read by the S3 fallback as a bucket.
		hs = append(hs, s3control.New(d.S3))
		hs = append(hs, s3.New(d.S3))
	}

	return hs, authzSets{jsonRPC: jsonRPC, authnOnly: authnOnly, query: queryHandlers}
}

// serverScope is the account, region and partition the gate authorizes in.
// It comes from the server's own configuration, never from the request.
func serverScope(d *Drivers) awsauthz.Scope {
	region := d.Region
	if region == "" {
		region = defaultScopeRegion
	}

	return awsauthz.Scope{AccountID: d.AccountID, Region: region, Partition: "aws"}
}

// defaultScopeRegion is the region assumed when Drivers names none, matching
// the STS handler's default.
const defaultScopeRegion = "us-east-1"

// composePreDispatch chains pre-dispatch hooks left to right: each may rewrite
// the request (the next hook sees the rewrite) and any may stop dispatch. Nil
// hooks are skipped, so an absent auth gate adds nothing.
func composePreDispatch(
	hooks ...func(http.ResponseWriter, *http.Request) (*http.Request, bool),
) func(http.ResponseWriter, *http.Request) (*http.Request, bool) {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		for _, hook := range hooks {
			if hook == nil {
				continue
			}

			var proceed bool
			if r, proceed = hook(w, r); !proceed {
				return r, false
			}
		}

		return r, true
	}
}

// cloudName names the cloud in the server's gates.
const cloudName = "aws"
