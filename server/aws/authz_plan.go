package aws

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// IAM service prefixes named in more than one place.
const (
	serviceCloudTrail = "cloudtrail"
	serviceDynamoDB   = "dynamodb"
)

// jsonRPCServiceByTarget maps a JSON-RPC X-Amz-Target prefix (the part before
// the operation, e.a. "DynamoDB_20120810." or "TrentService.") to the IAM
// service the operation belongs to. It is read only for handlers registered
// as JSON-RPC handlers (authorizer.jsonRPC), which route on that header, and
// the service it gives must equal the handler's own IAMService. Every
// JSON-RPC service the wire server serves must appear here; an unmapped
// target fails closed.
//
//nolint:gochecknoglobals // static protocol lookup table
var jsonRPCServiceByTarget = map[string]string{
	"DynamoDB_20120810.":                    serviceDynamoDB,
	"DynamoDBStreams_20120810.":             serviceDynamoDB,
	"AmazonSQS.":                            querySQS,
	"AmazonSSM.":                            "ssm",
	"TrentService.":                         "kms",
	"CertificateManager.":                   "acm",
	"AWSStepFunctions.":                     "states",
	"Kinesis_20131202.":                     "kinesis",
	"CloudTrail_20131101.":                  serviceCloudTrail,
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
}

// servicePrefix is the shape of an IAM service prefix ("s3",
// "resource-explorer-2"). A service-wide plan is only built for a name of
// this shape, so an empty or malformed IAMService can never be evaluated as
// a wildcard.
var servicePrefix = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// planKind is how one request is authorized, chosen from the handler that will
// serve it.
type planKind int

const (
	// planChecks: the handler (or the JSON-RPC table) named the IAM checks.
	planChecks planKind = iota
	// planUnknownOp: the handler cannot name the operation and will answer
	// with an error, so only unrestricted callers are let through to it.
	planUnknownOp
	// planJSONDeny: a JSON-RPC target the table does not bind to the handler.
	planJSONDeny
	// planServiceWide: a handler that only names its IAM service. Only a
	// grant covering every action of the service allows it.
	planServiceWide
	// planAuthnOnly: a handler IAM does not govern.
	planAuthnOnly
	// planUnmapped: anything else, including a request whose query string or
	// form body does not parse. Fails closed for restricted callers.
	planUnmapped
)

// authzPlan is the resolved authorization for one request.
type authzPlan struct {
	kind   planKind
	checks []awsauthz.Check
	// cond holds the service condition keys a ContextResolver returned.
	cond map[string]string
	// action names the operation in a deny message for the plans without
	// checks (the service-wide action for planServiceWide).
	action string
}

// resolvePlan picks the plan from the handler that will serve probe. parsed=false means the request did not parse.
func (a *authorizer) resolvePlan(probe *http.Request, h server.Handler, parsed bool) authzPlan {
	if !parsed {
		return authzPlan{kind: planUnmapped}
	}

	if plan, ok := a.resolverPlan(probe, h); ok {
		return plan
	}

	if a.jsonRPC[h] {
		return a.jsonRPCPlan(probe, h)
	}

	if svc := iamService(h); servicePrefix.MatchString(svc) {
		return authzPlan{kind: planServiceWide, action: svc + ":*"}
	}

	if a.authnOnly[h] {
		return authzPlan{kind: planAuthnOnly}
	}

	return authzPlan{kind: planUnmapped}
}

// resolverPlan is the plan of a handler that names its own checks (a
// Resolver, or a ContextResolver that also returns condition keys). ok=false
// when h is neither.
func (a *authorizer) resolverPlan(probe *http.Request, h server.Handler) (authzPlan, bool) {
	var (
		checks []awsauthz.Check
		cond   map[string]string
		known  bool
	)

	switch res := h.(type) {
	case awsauthz.ContextResolver:
		checks, cond, known = res.IAMChecksWithContext(probe, a.scope)
	case awsauthz.Resolver:
		checks, known = res.IAMChecks(probe, a.scope)
	default:
		return authzPlan{}, false
	}

	if !known {
		return authzPlan{kind: planUnknownOp, action: iamService(h) + ":" + rawOperation(probe)}, true
	}

	return authzPlan{kind: planChecks, checks: checks, cond: cond}, true
}

// jsonRPCPlan binds a JSON-RPC request to its action through the target
// table. The service the header names must be the handler's own, or the
// request fails closed. The resource is unknown: a JSON-RPC handler that can
// name its resources does so as a Resolver.
func (*authorizer) jsonRPCPlan(probe *http.Request, h server.Handler) authzPlan {
	service, op, ok := jsonRPCTarget(probe)
	if !ok || service != iamService(h) {
		return authzPlan{kind: planJSONDeny, action: service + ":" + op}
	}

	return authzPlan{kind: planChecks, checks: awsauthz.Single(service+":"+op, "")}
}

// forbiddenFor returns the first action of the plan that a credential of kind
// may never perform, or "".
func (p authzPlan) forbiddenFor(kind iamdriver.SessionKind) string {
	if kind == iamdriver.SessionNone {
		return ""
	}

	for _, c := range p.checks {
		if stssrv.Forbids(kind, c.Action) {
			return c.Action
		}
	}

	if p.action != "" && stssrv.Forbids(kind, p.action) {
		return p.action
	}

	return ""
}

// iamService returns the IAM service prefix a handler declares, or "".
func iamService(h server.Handler) string {
	if n, ok := h.(awsauthz.ServiceNamer); ok {
		return n.IAMService()
	}

	return ""
}

// rawOperation names, for the deny message only, an operation the handler
// cannot name: the form Action of a query request, else the operation in
// X-Amz-Target of a JSON-RPC one. It never decides the authorization.
func rawOperation(probe *http.Request) string {
	if probe.Form != nil {
		if a := probe.Form.Get("Action"); a != "" {
			return a
		}
	}

	target := probe.Header.Get("X-Amz-Target")
	if op := target[strings.LastIndexByte(target, '.')+1:]; op != "" {
		return op
	}

	return "UnknownOperation"
}

// jsonRPCTarget splits X-Amz-Target into the IAM service (through
// jsonRPCServiceByTarget) and the operation. ok=false when the header is
// missing, names no operation, or its prefix is not in the table.
func jsonRPCTarget(r *http.Request) (service, op string, ok bool) {
	target := r.Header.Get("X-Amz-Target")
	if target == "" {
		return "", "", false
	}

	dot := strings.LastIndexByte(target, '.')
	op = target[dot+1:]
	service, ok = jsonRPCServiceByTarget[target[:dot+1]]

	return service, op, ok && op != ""
}
