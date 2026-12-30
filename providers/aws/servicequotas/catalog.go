package servicequotas

import (
	_ "embed" // the catalog is embedded.
	"encoding/json"
	"fmt"
	"sync"

	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// unitNone is the unit AWS reports for a quota that is a plain count.
const unitNone = "None"

// quotasJSON lists adjustable AWS quotas with their service code, quota code,
// name and default value as published in the quota tables of the AWS General
// Reference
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
//go:embed quotas.json
var quotasJSON []byte

// servicesJSON lists the other services integrated with Service Quotas: those
// without a quota in quotasJSON. Each code is in the Service Quotas console
// links of the AWS General Reference, or in an export of the live ListServices
// result for us-east-1 (https://github.com/fanovilla/aws-default-service-quotas,
// June 2025), which also gives the names. Services neither source has, such as
// AWS STS and Savings Plans, are left out.
//
//go:embed services.json
var servicesJSON []byte

// catalog is the parsed form of the embedded files. Callers only read it.
type catalog struct {
	quotas   []driver.Quota
	byKey    map[string]int    // index in quotas, by quotaKey
	services map[string]string // names of every built-in service, by code
}

//nolint:gochecknoglobals // immutable catalog, parsed once
var builtIn = sync.OnceValue(parseCatalog)

// defaultQuotas returns the built-in quotas at their default values. They are
// shared and read-only.
func defaultQuotas() []driver.Quota { return builtIn().quotas }

// defaultQuota returns a copy of the built-in quota with this quotaKey.
func defaultQuota(k string) (driver.Quota, bool) {
	c := builtIn()

	i, ok := c.byKey[k]
	if !ok {
		return driver.Quota{}, false
	}

	return c.quotas[i], true
}

// serviceNames returns the names of the built-in services by code, including
// those without quotas. The map is shared and read-only.
func serviceNames() map[string]string { return builtIn().services }

func parseCatalog() catalog {
	c := catalog{byKey: map[string]int{}, services: map[string]string{}}

	for _, services := range [][]catalogService{mustParse(quotasJSON), mustParse(servicesJSON)} {
		for i := range services {
			svc := &services[i]
			c.services[svc.Code] = svc.Name

			for j := range svc.Quotas {
				c.byKey[quotaKey(svc.Code, svc.Quotas[j].Code)] = len(c.quotas)
				c.quotas = append(c.quotas, svc.Quotas[j].quota(svc))
			}
		}
	}

	return c
}

// mustParse decodes an embedded file. The file is part of the build, so a parse
// failure is a programming error.
func mustParse(data []byte) []catalogService {
	var services []catalogService
	if err := json.Unmarshal(data, &services); err != nil {
		panic(fmt.Sprintf("servicequotas: embedded catalog: %v", err))
	}

	return services
}

// catalogService is one service of the catalog.
type catalogService struct {
	Code   string         `json:"code"`
	Name   string         `json:"name"`
	Global bool           `json:"global"` // the quotas apply to the account in every Region
	Quotas []catalogQuota `json:"quotas"`
}

// catalogQuota is one quota of the catalog. Every entry is adjustable.
type catalogQuota struct {
	Code      string  `json:"code"`
	Name      string  `json:"name"`
	Value     float64 `json:"value"`
	PerSecond bool    `json:"perSecond"`
	// ResourceType is set for a resource-level quota: the type of resource the
	// quota applies to.
	ResourceType string `json:"resourceType"`
}

func (c *catalogQuota) quota(svc *catalogService) driver.Quota {
	q := driver.Quota{
		ServiceCode: svc.Code, ServiceName: svc.Name,
		QuotaCode: c.Code, QuotaName: c.Name,
		Unit: unitNone, DefaultValue: c.Value, Value: c.Value,
		Adjustable: true, GlobalQuota: svc.Global,
	}

	if c.PerSecond {
		q.Period = driver.Period{Unit: driver.PeriodSecond, Value: 1}
	}

	if c.ResourceType != "" {
		q.Context = driver.Context{ID: driver.ContextAll, Scope: driver.LevelResource, ScopeType: c.ResourceType}
	}

	return q
}
