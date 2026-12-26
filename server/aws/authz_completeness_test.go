package aws

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
)

// fullServer builds every AWS handler with the ones IAM does not govern,
// and a server over them for the routing checks.
func fullServer(t *testing.T) (*server.Server, []server.Handler, map[server.Handler]bool) {
	t.Helper()

	d := DriversFrom(cloudemu.NewAWS())
	d.EnforceAuth = true
	d.K8sAPI = kubernetes.NewAPIServer()

	hs, authnOnly := handlers(d)

	return server.MustNew(server.Gates{Cloud: "aws"}, hs...), hs, authnOnly
}

// targetServices is the IAM service of every X-Amz-Target prefix the server
// serves, written down here independently of the handlers' routes.
func targetServices() map[string]string {
	return map[string]string{
		"DynamoDB_20120810.":                    "dynamodb",
		"DynamoDBStreams_20120810.":             "dynamodb",
		"AmazonSQS.":                            "sqs",
		"AmazonSSM.":                            "ssm",
		"TrentService.":                         "kms",
		"CertificateManager.":                   "acm",
		"AWSStepFunctions.":                     "states",
		"Kinesis_20131202.":                     "kinesis",
		"CloudTrail_20131101.":                  "cloudtrail",
		"AWSGlue.":                              "glue",
		"OpenSearchServerless.":                 "aoss",
		"AWSKendraFrontendService.":             "kendra",
		"AmazonAthena.":                         "athena",
		"AWSCognitoIdentityProviderService.":    "cognito-idp",
		"StarlingDoveService.":                  "config",
		"AWSWAF_20190729.":                      "wafv2",
		"AmazonEC2ContainerServiceV20141113.":   "ecs",
		"AmazonEC2ContainerRegistry_V20150921.": "ecr",
		"Route53Resolver.":                      "route53resolver",
		"AWSEvents.":                            "events",
		"Logs_20140328.":                        "logs",
		"GraniteServiceVersion20100801.":        "cloudwatch",
		"SageMaker.":                            "sagemaker",
		"secretsmanager.":                       "secretsmanager",
		"KeyspacesService.":                     "cassandra",
		"AmazonMemoryDB.":                       "memorydb",
		"NetworkFirewall_20201112.":             "network-firewall",
		"ResourceGroupsTaggingAPI_20170126.":    "tag",
		"TransferService.":                      "transfer",
		"Timestream_20181101.":                  "timestream",
		"HealthLake.":                           "healthlake",
		"AppRunner.":                            "apprunner",
		"GlobalAccelerator_V20180706.":          "globalaccelerator",
		"AWSInsightsIndexService.":              "ce",
		"ServiceQuotasV20190624.":               "servicequotas",
		"ElasticMapReduce.":                     "elasticmapreduce",
		"com.amazonaws.cloudtrail.v20131101.CloudTrail_20131101.": "cloudtrail",
	}
}

// targetPrefixes are the X-Amz-Target prefixes h declares.
func targetPrefixes(h server.Handler) []string {
	var out []string

	for _, r := range h.Routes() {
		if p := r.Match.TargetPrefix; p != "" {
			out = append(out, p)
		}
	}

	return out
}

// TestEveryHandlerDeclaresAuthorization fails when a handler is registered
// without telling the gate how IAM authorizes it. Every handler must name its
// IAM service; a JSON-RPC route must name an operation prefix of targetServices; only
// the Kubernetes data plane is left to authentication alone.
func TestEveryHandlerDeclaresAuthorization(t *testing.T) {
	_, hs, authnOnly := fullServer(t)

	if len(hs) < 70 {
		t.Fatalf("only %d handlers registered; the full server should have every service", len(hs))
	}

	for _, h := range hs {
		name := fmt.Sprintf("%T", h)
		svc := iamService(h)
		switch {
		case authnOnly[h]:
			if name != "*kubernetes.Handler" {
				t.Errorf("%s is authn-only; only the Kubernetes data plane may be", name)
			}
		case !servicePrefix.MatchString(svc):
			t.Errorf("%s declares no valid IAM service (%q)", name, svc)
		}

		for _, prefix := range targetPrefixes(h) {
			if got := targetServices()[prefix]; got != svc {
				t.Errorf("target prefix %s of %s: IAM service %q in the table, %q on the handler", prefix, name, got, svc)
			}
		}
	}

	if len(authnOnly) != 1 {
		t.Errorf("authn-only handlers = %d, want 1 (Kubernetes)", len(authnOnly))
	}
}

// TestHandlerIAMServicesMatchTable pins every handler's IAM service prefix,
// and checks that each X-Amz-Target prefix routes to a handler that declares
// the same service, and to a plan that names that service and operation.
func TestHandlerIAMServicesMatchTable(t *testing.T) {
	want := map[string]string{
		// Tier 1: op-level checks.
		"*iam.Handler": "iam", "*sts.Handler": "sts", "*rds.Handler": "rds", "*redshift.Handler": "redshift",
		"*elasticache.Handler": "elasticache", "*elbv2.Handler": "elasticloadbalancing", "*sns.Handler": "sns",
		"*cloudformation.Handler": "cloudformation", "*cloudwatch.Handler": "cloudwatch", "*ec2.Handler": "ec2",
		"*sagemaker.Handler": "sagemaker", "*s3.Handler": "s3", "*s3control.Handler": "s3", "*lambda.Handler": "lambda",
		"*route53.Handler": "route53", "*cloudfront.Handler": "cloudfront",
		// Tier 0: REST, service level.
		"*apigateway.Handler": "apigateway", "*apigateway.DataPlane": "execute-api", "*apigatewayv2.Handler": "apigateway", "*apigatewayv2.DataPlane": "execute-api", "*eks.Handler": "eks",
		"*efs.Handler": "elasticfilesystem", "*batch.Handler": "batch",
		"*sesv2.Handler": "ses", "*opensearch.Handler": "es", "*appsync.Handler": "appsync", "*appflow.Handler": "appflow",
		"*mwaa.Handler": "airflow", "*mq.Handler": "mq", "*codeartifact.Handler": "codeartifact", "*backup.Handler": "backup",
		"*fis.Handler": "fis", "*grafana.Handler": "grafana", "*eventbridgescheduler.Handler": "scheduler",
		"*aps.Handler": "aps", "*kafka.Handler": "kafka", "*guardduty.Handler": "guardduty", "*bedrock.Handler": "bedrock",
		"*bedrockagent.Handler": "bedrock", "*bedrockagentruntime.Handler": "bedrock",
		"*resourceexplorer2.Handler": "resource-explorer-2", "*kinesisvideo.Handler": "kinesisvideo",
		"*location.Handler": "geo", "*vpclattice.Handler": "vpc-lattice", "*savingsplans.Handler": "savingsplans",
		// JSON-RPC.
		"*dynamodb.Handler": "dynamodb", "*dynamodb.StreamsHandler": "dynamodb", "*sqs.Handler": "sqs", "*ssm.Handler": "ssm",
		"*kms.Handler": "kms", "*acm.Handler": "acm", "*sfn.Handler": "states", "*kinesis.Handler": "kinesis",
		"*cloudtrail.Handler": "cloudtrail", "*glue.Handler": "glue", "*aoss.Handler": "aoss", "*kendra.Handler": "kendra",
		"*athena.Handler": "athena", "*cognito.Handler": "cognito-idp", "*cognito.WellKnown": "cognito-idp", "*configservice.Handler": "config",
		"*wafv2.Handler": "wafv2", "*ecs.Handler": "ecs", "*ecr.Handler": "ecr", "*route53resolver.Handler": "route53resolver",
		"*ecr.DataPlane":       "ecr",
		"*eventbridge.Handler": "events", "*cloudwatchlogs.Handler": "logs", "*secretsmanager.Handler": "secretsmanager",
		"*keyspaces.Handler": "cassandra", "*keyspaces.CBORHandler": "cassandra", "*memorydb.Handler": "memorydb", "*networkfirewall.Handler": "network-firewall",
		"*resourcegroupstaggingapi.Handler": "tag", "*transfer.Handler": "transfer", "*timestreamwrite.Handler": "timestream",
		"*healthlake.Handler": "healthlake", "*apprunner.Handler": "apprunner", "*globalaccelerator.Handler": "globalaccelerator",
		"*costexplorer.Handler": "ce", "*servicequotas.Handler": "servicequotas", "*emr.Handler": "elasticmapreduce",
		// Kubernetes RBAC, not IAM.
		"*kubernetes.Handler": "",
	}

	srv, hs, _ := fullServer(t)

	for _, h := range hs {
		name := fmt.Sprintf("%T", h)

		svc, ok := want[name]
		if !ok {
			t.Errorf("%s is not in this table; add its IAM service prefix", name)
			continue
		}

		if got := iamService(h); got != svc {
			t.Errorf("%s IAMService = %q, want %q", name, got, svc)
		}
	}

	g := &gateConfig{}

	for prefix, svc := range targetServices() {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
		req.Header.Set("X-Amz-Target", prefix+"Probe")
		req.Header.Set("Content-Type", amzJSON11)

		_, route, h := srv.Resolve(req)
		if h == nil {
			t.Errorf("target prefix %s routes to no handler", prefix)
			continue
		}

		_, resolver := h.(awsauthz.Resolver)
		if plan := g.resolvePlan(req, route, h, true); !resolver &&
			(plan.kind != planChecks || len(plan.checks) != 1 || plan.checks[0].Action != svc+":Probe") {
			t.Errorf("target prefix %s on %T: plan %+v, want the check %s:Probe", prefix, h, plan, svc)
		}

		if got := iamService(h); got != svc {
			t.Errorf("target prefix %s maps to %q but routes to %T serving %q", prefix, svc, h, got)
		}
	}
}

// TestOpLevelRESTHandlersAreResolvers pins the REST handlers that name the IAM
// action and resource of each operation, so none falls back to service-level
// authorization unnoticed.
func TestOpLevelRESTHandlersAreResolvers(t *testing.T) {
	want := map[string]bool{
		"*s3.Handler": true, "*lambda.Handler": true, "*route53.Handler": true, "*cloudfront.Handler": true,
	}

	_, hs, _ := fullServer(t)

	for _, h := range hs {
		name := fmt.Sprintf("%T", h)
		if !want[name] {
			continue
		}

		delete(want, name)

		if _, ok := h.(awsauthz.Resolver); !ok {
			t.Errorf("%s is not a Resolver", name)
		}
	}

	for name := range want {
		t.Errorf("%s is not registered", name)
	}
}
