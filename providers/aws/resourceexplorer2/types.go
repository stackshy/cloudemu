package resourceexplorer2

import (
	"context"
	_ "embed"
	"strings"
	"unicode"

	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

const (
	regionGlobal = "global"
	serviceIAM   = "iam"

	serviceRoute53 = "route53"

	typeIAMGroup     = "iam:group"
	typeLoadBalancer = "elasticloadbalancing:loadbalancer"
	arnLBMarker      = ":loadbalancer/"
	maxTypesPage     = 1000
)

// supportedTypes is the published table of searchable resource types, one per
// line: "Resource types you can search for with Resource Explorer" in the AWS
// Resource Explorer User Guide.
//
//go:embed supported_types.txt
var supportedTypes string

// awsTypes maps an inventory row's service and type to the resource type
// Resource Explorer reports.
//
//nolint:gochecknoglobals // immutable lookup table.
var awsTypes = map[[2]string]string{
	{resourcediscovery.ServiceCompute, resourcediscovery.TypeInstance}:             "ec2:instance",
	{resourcediscovery.ServiceCompute, resourcediscovery.TypeVolume}:               "ec2:volume",
	{resourcediscovery.ServiceCompute, resourcediscovery.TypeSnapshot}:             "ec2:snapshot",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeVPC}:               "ec2:vpc",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeSubnet}:            "ec2:subnet",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeSecurityGroup}:     "ec2:security-group",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeNetworkIface}:      "ec2:network-interface",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeElasticIP}:         "ec2:elastic-ip",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeNATGateway}:        "ec2:natgateway",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeInternetGateway}:   "ec2:internet-gateway",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypePeeringConnection}: "ec2:vpc-peering-connection",
	{resourcediscovery.ServiceNetworking, resourcediscovery.TypeRouteTable}:        "ec2:route-table",
	{resourcediscovery.ServiceStorage, resourcediscovery.TypeBucket}:               "s3:bucket",
	{resourcediscovery.ServiceDatabase, resourcediscovery.TypeTable}:               "dynamodb:table",
	{resourcediscovery.ServiceServerless, resourcediscovery.TypeFunction}:          "lambda:function",
	{resourcediscovery.ServiceKubernetes, resourcediscovery.TypeCluster}:           "eks:cluster",
	{resourcediscovery.ServiceKubernetes, resourcediscovery.TypeNodeGroup}:         "eks:nodegroup",
	{resourcediscovery.ServiceRelationalDB, resourcediscovery.TypeDBInstance}:      "rds:db",
	{resourcediscovery.ServiceRelationalDB, resourcediscovery.TypeDBCluster}:       "rds:cluster",
	{resourcediscovery.ServiceRelationalDB, resourcediscovery.TypeDBSnapshot}:      "rds:snapshot",
	{resourcediscovery.ServiceRelationalDB, resourcediscovery.TypeDBProxy}:         "rds:db-proxy",
	{resourcediscovery.ServiceSecrets, resourcediscovery.TypeSecret}:               "secretsmanager:secret",
	{resourcediscovery.ServiceContainer, resourcediscovery.TypeRepository}:         "ecr:repository",
	{resourcediscovery.ServiceQueue, resourcediscovery.TypeQueue}:                  "sqs:queue",
	{resourcediscovery.ServiceNotif, resourcediscovery.TypeTopic}:                  "sns:topic",
	{resourcediscovery.ServiceDNS, resourcediscovery.TypeZone}:                     "route53:hostedzone",
	{resourcediscovery.ServiceLogging, resourcediscovery.TypeLogGroup}:             "logs:log-group",
	{resourcediscovery.ServiceCache, resourcediscovery.TypeCacheCluster}:           "elasticache:cluster",
	{resourcediscovery.ServiceLB, resourcediscovery.TypeLoadBalancer}:              typeLoadBalancer,
	{resourcediscovery.ServiceMonitoring, resourcediscovery.TypeAlarm}:             "cloudwatch:alarm",
	{resourcediscovery.ServiceSageMaker, resourcediscovery.TypeMLCluster}:          "sagemaker:cluster",
	{resourcediscovery.ServiceSageMaker, resourcediscovery.TypeMLProject}:          "sagemaker:project",
	{resourcediscovery.ServiceSageMaker, resourcediscovery.TypeMLImage}:            "sagemaker:image",
}

// awsType returns the service and service:type Resource Explorer reports for r.
func awsType(r *resourcediscovery.Resource) (service, resourceType string) {
	resourceType, ok := awsTypes[[2]string{r.Service, r.Type}]
	if !ok {
		resourceType = r.Service + ":" + hyphenate(r.Type)
	}

	service, _, _ = strings.Cut(resourceType, ":")

	switch resourceType {
	case typeLoadBalancer:
		// loadbalancer/app/<name>/<id>; a classic one is loadbalancer/<name>.
		if _, rest, found := strings.Cut(r.ARN, arnLBMarker); found {
			if kind, _, nested := strings.Cut(rest, "/"); nested {
				resourceType += "/" + kind
			}
		}
	case "network-firewall:rule-group":
		resourceType = "network-firewall:stateful-rulegroup"
		if strings.Contains(r.ARN, ":stateless-rulegroup/") {
			resourceType = "network-firewall:stateless-rulegroup"
		}
	}

	return service, resourceType
}

// hyphenate turns NotebookInstance into notebook-instance. A name that does not
// start with a capital is an AWS type already.
func hyphenate(s string) string {
	if s == "" || !unicode.IsUpper(rune(s[0])) {
		return s
	}

	var b strings.Builder

	for i, r := range s {
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte('-')
		}

		b.WriteRune(unicode.ToLower(r))
	}

	return b.String()
}

func isGlobalService(service string) bool {
	switch service {
	case serviceIAM, serviceRoute53, "cloudfront", "globalaccelerator":
		return true
	default:
		return false
	}
}

// ListSupportedResourceTypes lists the resource types AWS documents as
// searchable. The emulator's inventory holds only some of them.
func (*Mock) ListSupportedResourceTypes(
	_ context.Context, page driver.Page,
) (types []driver.SupportedResourceType, nextToken string, err error) {
	names := strings.Fields(supportedTypes)
	all := make([]driver.SupportedResourceType, len(names))

	for i, name := range names {
		service, _, _ := strings.Cut(name, ":")
		all[i] = driver.SupportedResourceType{Service: service, ResourceType: name}
	}

	return paginate(all, func(t driver.SupportedResourceType) []string { return []string{t.ResourceType} }, page, maxTypesPage)
}
