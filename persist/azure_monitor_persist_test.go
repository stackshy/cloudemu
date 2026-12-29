package persist_test

import (
	"net/http"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

// TestAzureMonitorStateSurvivesRestore: Azure Monitor resources, diagnostic
// settings, App Insights API keys and Log Analytics workspace metadata and
// children read back the same after a snapshot round trip.
func TestAzureMonitorStateSurvivesRestore(t *testing.T) {
	const (
		rg  = "/subscriptions/00000000-0000-0000-0000-0000000000b1/resourceGroups/rg1"
		ws  = rg + "/providers/Microsoft.OperationalInsights/workspaces/wsmon1"
		ins = rg + "/providers/Microsoft.Insights/"
		ai  = ins + "components/ai1"
	)

	putRG := wireCall{http.MethodPut, rg + "?api-version=2021-04-01", `{"location":"eastus"}`}

	reads := []string{
		ws + "?api-version=2022-10-01",
		ws + "/savedSearches/q1?api-version=2020-08-01",
		ws + "/tables/T1_CL?api-version=2022-10-01",
		ins + "scheduledQueryRules/sq1?api-version=2023-03-15-preview",
		ins + "dataCollectionRules/dcr1?api-version=2023-03-11",
		ins + "webtests/wt1?api-version=2022-06-15",
		rg + "/providers/Microsoft.OperationsManagement/solutions/Updates(wsmon1)?api-version=2015-11-01-preview",
		ws + "/providers/microsoft.insights/diagnosticSettings/ds1?api-version=2021-05-01-preview",
		ai + "/ApiKeys?api-version=2015-05-01",
	}

	src := cloudemu.NewAzure(config.WithAzureSubscriptions("00000000-0000-0000-0000-0000000000b1"))
	srcSrv := azureserver.NewFromProvider(src)

	mustWire(t, srcSrv, []wireCall{
		putRG,
		{http.MethodPut, ws + "?api-version=2022-10-01",
			`{"location":"westus2","properties":{"retentionInDays":60,"sku":{"name":"PerGB2018"},"workspaceCapping":{"dailyQuotaGb":2}}}`},
		{http.MethodPut, ws + "/savedSearches/q1?api-version=2020-08-01",
			`{"properties":{"category":"c","displayName":"q1","query":"Heartbeat"}}`},
		{http.MethodPut, ws + "/tables/T1_CL?api-version=2022-10-01", `{"properties":{"retentionInDays":30}}`},
		{http.MethodPut, ins + "scheduledQueryRules/sq1?api-version=2023-03-15-preview",
			`{"location":"westus2","properties":{"scopes":["` + ws + `"],"criteria":{"allOf":[{"query":"Heartbeat"}]}}}`},
		{http.MethodPut, ins + "dataCollectionRules/dcr1?api-version=2023-03-11",
			`{"location":"westus2","properties":{"destinations":{"logAnalytics":[{"name":"la","workspaceResourceId":"` + ws +
				`"}]},"dataFlows":[{"streams":["Microsoft-Syslog"],"destinations":["la"]}]}}`},
		{http.MethodPut, ins + "webtests/wt1?api-version=2022-06-15",
			`{"location":"westus2","properties":{"SyntheticMonitorId":"wt1","Name":"wt1","Kind":"ping","Locations":[{"Id":"us-va-ash-azr"}]}}`},
		{http.MethodPut, rg + "/providers/Microsoft.OperationsManagement/solutions/Updates(wsmon1)?api-version=2015-11-01-preview",
			`{"location":"westus2","plan":{"name":"Updates(wsmon1)","publisher":"Microsoft","product":"OMSGallery/Updates"},` +
				`"properties":{"workspaceResourceId":"` + ws + `"}}`},
		{http.MethodPut, ws + "/providers/microsoft.insights/diagnosticSettings/ds1?api-version=2021-05-01-preview",
			`{"properties":{"workspaceId":"` + ws + `","logs":[{"category":"Audit","enabled":true}]}}`},
		{http.MethodPut, ai + "?api-version=2020-02-02", `{"location":"westus2","kind":"web","properties":{"Application_Type":"web"}}`},
		{http.MethodPost, ai + "/ApiKeys?api-version=2015-05-01", `{"name":"k1","linkedReadProperties":["` + ai + `/api"]}`},
	})

	dst := cloudemu.NewAzure()
	roundTrip(t, "azure", snapServices(t, src), snapServices(t, dst))

	dstSrv := azureserver.NewFromProvider(dst)
	mustWire(t, dstSrv, []wireCall{putRG})
	assertSameReads(t, srcSrv, dstSrv, reads)
}
