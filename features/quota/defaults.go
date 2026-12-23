package quota

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
)

// unitNone is the unit AWS reports for a quota that is a plain count.
const unitNone = "None"

// awsCatalogJSON lists adjustable AWS quotas with their service code, quota
// code, name and default value as published in the quota tables of the AWS
// General Reference
// (https://docs.aws.amazon.com/general/latest/gr/aws-service-information.html).
//
// It holds only quotas whose default is one plain number in every Region.
// Quotas with a per-Region default or a size unit are left out, and so are
// quotas that are not adjustable, because the reference gives no code for them.
// The EC2 On-Demand and Spot instance quotas come from the EC2 user guide, where
// the reference points for them
// (https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-on-demand-instances.html
// and .../using-spot-limits.html).
//
//go:embed aws_catalog.json
var awsCatalogJSON []byte

// awsServicesJSON lists the other services integrated with Service Quotas: those
// without a quota in awsCatalogJSON. Each code is in the Service Quotas console
// links of the AWS General Reference, or in an export of the live ListServices
// result for us-east-1 (https://github.com/fanovilla/aws-default-service-quotas,
// June 2025), which also gives the names. Services neither source has, such as
// AWS STS and Savings Plans, are left out.
//
//go:embed aws_services.json
var awsServicesJSON []byte

// awsCatalog and awsServices parse the embedded files once.
//
//nolint:gochecknoglobals // caches the parsed form of embedded constants.
var (
	awsCatalog  = sync.OnceValue(func() []catalogService { return mustParse(awsCatalogJSON) })
	awsServices = sync.OnceValue(func() []catalogService { return mustParse(awsServicesJSON) })
)

// mustParse decodes an embedded file. The file is part of the build, so a parse
// failure is a programming error.
func mustParse(data []byte) []catalogService {
	var services []catalogService
	if err := json.Unmarshal(data, &services); err != nil {
		panic(fmt.Sprintf("quota: embedded AWS catalog: %v", err))
	}

	return services
}

// catalogService is one service of the seed catalog.
type catalogService struct {
	Code   string         `json:"code"`
	Name   string         `json:"name"`
	Global bool           `json:"global"` // the quotas apply to the account in every Region
	Quotas []catalogQuota `json:"quotas"`
}

// catalogQuota is one quota of the seed catalog. Every entry is adjustable.
type catalogQuota struct {
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	Value     float64 `json:"value"`
	PerSecond bool    `json:"perSecond"`
	// ResourceType is set for a resource-level quota: the type of resource the
	// quota applies to.
	ResourceType string `json:"resourceType"`
}

// quota expands the catalog entry into the Quota the registry stores.
func (c *catalogQuota) quota(svc *catalogService) Quota {
	q := Quota{
		ServiceCode: svc.Code, ServiceName: svc.Name,
		QuotaCode: c.Code, QuotaName: c.Name,
		Unit: unitNone, DefaultValue: c.Value, Value: c.Value,
		Adjustable: true, GlobalQuota: svc.Global,
	}

	if c.PerSecond {
		q.Period = Period{Unit: PeriodSecond, Value: 1}
	}

	if c.ResourceType != "" {
		q.Context = Context{ID: ContextAll, Scope: LevelResource, ScopeType: c.ResourceType}
	}

	return q
}

// NewAWSDefaults returns a registry seeded with the AWS default quota catalog.
// Callers can further Set or SetOverride entries afterwards.
func NewAWSDefaults(clock config.Clock) *Registry {
	r := New(clock)
	r.builtIn = awsDefaultQuotas
	r.quotas = r.builtIn()

	for _, services := range [][]catalogService{awsCatalog(), awsServices()} {
		for i := range services {
			r.services[services[i].Code] = services[i].Name
		}
	}

	return r
}

// awsDefaultQuotas returns a fresh copy of the catalog's quotas at their default
// values.
func awsDefaultQuotas() map[string]*Quota {
	quotas := make(map[string]*Quota)

	catalog := awsCatalog()
	for i := range catalog {
		svc := &catalog[i]

		for j := range svc.Quotas {
			q := svc.Quotas[j].quota(svc)
			quotas[key(q.ServiceCode, q.QuotaCode)] = &q
		}
	}

	return quotas
}
