package azure

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/insights/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	pdnsdriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// TestAzureOnlyResourcesAreListed: a resource only Azure has is in the
// inventory with its own group, and a metric alert is there once, not again as
// the alarm behind it.
func TestAzureOnlyResourcesAreListed(t *testing.T) {
	ctx := t.Context()
	p := New()

	if _, _, err := p.PrivateDNS.CreateOrUpdatePrivateZone(ctx, "rg", "x.test", pdnsdriver.PrivateZone{Location: "global"}); err != nil {
		t.Fatal(err)
	}

	p.VNet.PutAzureLocalNetworkGateway(ctx, netdriver.AzureLocalNetworkGateway{Name: "lng", ResourceGroup: "rg", Location: "eastus"})

	vm := "/subscriptions/" + p.SubscriptionID + "/resourceGroups/rg/providers/Microsoft.Compute/virtualMachines/vm"

	_, _, err := p.Insights.CreateOrUpdateResource(ctx, &driver.Resource{
		Subscription: p.SubscriptionID, ResourceGroup: "rg", Type: driver.TypeMetricAlerts, Name: "cpu", Location: "global",
		Properties: map[string]any{
			"severity": 3, "enabled": true, "scopes": []any{vm}, "evaluationFrequency": "PT1M", "windowSize": "PT5M",
			"criteria": map[string]any{
				"odata.type": "Microsoft.Azure.Monitor.SingleResourceMultipleMetricCriteria",
				"allOf": []any{map[string]any{
					"name": "c", "criterionType": "StaticThresholdCriterion", "metricName": "Percentage CPU",
					"metricNamespace": "Microsoft.Compute/virtualMachines", "operator": "GreaterThan", "threshold": 80.0, "timeAggregation": "Average",
				}},
			},
		},
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	if err := p.Monitor.CreateAlarm(ctx, mondriver.AlarmConfig{
		Name: "own", Namespace: "n", MetricName: "m", ComparisonOperator: "GreaterThanThreshold", Period: 60, EvaluationPeriods: 1,
	}); err != nil {
		t.Fatal(err)
	}

	all, err := p.ResourceDiscovery.List(ctx, resourcediscovery.Query{})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range all {
		if _, id, ok := strings.Cut(all[i].ARN, "/resourceGroups/"); ok {
			got = append(got, fmt.Sprintf("%s/%s %s", all[i].Service, all[i].Type, id))
		}
	}

	want := []string{
		"insights/metricAlerts rg/providers/Microsoft.Insights/metricAlerts/cpu",
		"networking/LocalNetworkGateway rg/providers/Microsoft.Network/localNetworkGateways/lng",
		"networking/PrivateDnsZone rg/providers/Microsoft.Network/privateDnsZones/x.test",
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%q is not listed", w)
		}
	}

	alarms := slices.DeleteFunc(got, func(s string) bool { return !strings.HasPrefix(s, "monitoring/Alarm") })
	if len(alarms) != 1 || !strings.HasSuffix(alarms[0], "/own") {
		t.Errorf("alarms = %q, want only the one made through the monitoring API", alarms)
	}
}
