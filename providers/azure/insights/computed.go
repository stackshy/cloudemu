package insights

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/stackshy/cloudemu/v2/services/insights/driver"
)

const (
	provisioningSucceeded = "Succeeded"
	defaultSQRKind        = "LogAlert"
	immutableIDHexLen     = 32
	immutableIDBytes      = immutableIDHexLen / 2
)

// applyComputed fills in the fields Azure computes. Fields fixed at create
// (a DCR's immutableId, a query rule's createdWithApiVersion) are carried over
// from the existing resource on update.
func applyComputed(res, existing *driver.Resource, apiVersion string) {
	p := res.Properties

	switch res.Type {
	case driver.TypeMetricAlerts:
		setDefault(p, "provisioningState", provisioningSucceeded)
		// autoMitigate defaults to true when the request omits it.
		setDefault(p, "autoMitigate", true)
	case driver.TypeScheduledQueryRules:
		computeScheduledQueryRule(res, existing, apiVersion)
	case driver.TypeDataCollectionRules:
		p["provisioningState"] = provisioningSucceeded
		p["immutableId"] = immutableID(existing)
	case driver.TypeWebTests, driver.TypeSolutions:
		p["provisioningState"] = provisioningSucceeded
	case driver.TypeAutoscaleSettings:
		setDefault(p, "name", res.Name)
	}
}

func computeScheduledQueryRule(res, existing *driver.Resource, apiVersion string) {
	if res.Extra == nil {
		res.Extra = map[string]any{}
	}

	if s, _ := res.Extra["kind"].(string); s == "" {
		res.Extra["kind"] = defaultSQRKind
	}

	created := apiVersion

	if existing != nil {
		if v := str(existing.Properties, "createdWithApiVersion"); v != "" {
			created = v
		}
	}

	p := res.Properties
	p["createdWithApiVersion"] = created
	p["isLegacyLogAnalyticsRule"] = false
	p["isWorkspaceAlertsStorageConfigured"] = false
}

// immutableID returns the DCR's immutable id: "dcr-" and 32 random hex digits,
// fixed at create. A deleted and recreated rule gets a new one.
func immutableID(existing *driver.Resource) string {
	if existing != nil {
		if v := str(existing.Properties, "immutableId"); v != "" {
			return v
		}
	}

	b := make([]byte, immutableIDBytes)
	_, _ = rand.Read(b)

	return "dcr-" + hex.EncodeToString(b)
}

func setDefault(p map[string]any, key string, v any) {
	if _, ok := p[key]; !ok {
		p[key] = v
	}
}
