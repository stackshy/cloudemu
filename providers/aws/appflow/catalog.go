package appflow

import (
	"encoding/json"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// Connector types AppFlow provides that are named more than once below.
const (
	typeSalesforce       = "Salesforce"
	typeRedshift         = "Redshift"
	typeS3               = "S3"
	typeMarketo          = "Marketo"
	typeZendesk          = "Zendesk"
	typeSnowflake        = "Snowflake"
	typeEventBridge      = "EventBridge"
	typeLookoutMetrics   = "LookoutMetrics"
	typeUpsolver         = "Upsolver"
	typeHoneycode        = "Honeycode"
	typeCustomerProfiles = "CustomerProfiles"
	typeSAPOData         = "SAPOData"
	typeSingular         = "Singular"
	typeTrendmicro       = "Trendmicro"
)

// Fastest schedule a source supports, as an offset into scheduleFrequencies.
const (
	everyMinute = iota
	everyHour
	everyDay
)

// scheduleFrequencies returns the schedule frequencies, most to least frequent.
func scheduleFrequencies() []string {
	return []string{"BYMINUTE", "HOURLY", "DAILY", "WEEKLY", "MONTHLY", "ONCE"}
}

// commonDestinations returns the destinations most SaaS sources support.
func commonDestinations() []string {
	return []string{
		typeCustomerProfiles, typeHoneycode, typeLookoutMetrics, typeRedshift, typeS3, typeMarketo,
		typeSalesforce, typeSnowflake, typeUpsolver, typeZendesk, driver.ConnectorTypeCustom,
	}
}

func without(list []string, drop string) []string {
	return slices.DeleteFunc(list, func(s string) bool { return s == drop })
}

// source describes a connector that can be read from.
func source(connectorType, metadata string, fastest int, destinations []string) driver.ConnectorConfiguration {
	return driver.ConnectorConfiguration{
		ConnectorType:                  connectorType,
		ConnectorDescription:           connectorType,
		CanUseAsSource:                 true,
		ConnectorMetadata:              json.RawMessage(metadata),
		SupportedDestinationConnectors: destinations,
		SupportedSchedulingFrequencies: scheduleFrequencies()[fastest:],
		SupportedTriggerTypes:          []string{driver.TriggerScheduled, driver.TriggerOnDemand},
	}
}

// destination describes a connector that can only be written to.
func destination(connectorType, metadata string) driver.ConnectorConfiguration {
	return driver.ConnectorConfiguration{
		ConnectorType: connectorType, ConnectorDescription: connectorType,
		CanUseAsDestination: true, ConnectorMetadata: json.RawMessage(metadata),
	}
}

// builtinConnectors returns the connectors AppFlow provides, ordered by type. What
// each supports is taken from its page in the AppFlow user guide: source or
// destination, supported destinations, fastest schedule, and PrivateLink.
func builtinConnectors() []driver.ConnectorConfiguration {
	out := []driver.ConnectorConfiguration{
		source("Amplitude", `{"Amplitude":{}}`, everyDay, []string{typeLookoutMetrics, typeS3, driver.ConnectorTypeCustom}),
		destination(typeCustomerProfiles, `{"CustomerProfiles":{}}`),
		source("Datadog", `{"Datadog":{}}`, everyMinute, without(commonDestinations(), typeLookoutMetrics)),
		source("Dynatrace", `{"Dynatrace":{}}`, everyMinute, commonDestinations()),
		destination(typeEventBridge, `{"EventBridge":{}}`),
		source("Googleanalytics", `{"GoogleAnalytics":{}}`, everyDay,
			[]string{typeLookoutMetrics, typeS3, typeUpsolver, driver.ConnectorTypeCustom}),
		destination(typeHoneycode, `{"Honeycode":{}}`),
		source("Infornexus", `{"InforNexus":{}}`, everyMinute, commonDestinations()),
		destination(typeLookoutMetrics, ""),
		source(typeMarketo, `{"Marketo":{}}`, everyHour, commonDestinations()),
		source("Pardot", `{"Pardot":{}}`, everyMinute, append(commonDestinations(), typeEventBridge)),
		destination(typeRedshift, `{"Redshift":{}}`),
		source(typeS3, `{"S3":{}}`, everyMinute, append(without(commonDestinations(), typeLookoutMetrics), typeSAPOData)),
		source(typeSAPOData, `{"SAPOData":{}}`, everyMinute,
			[]string{typeCustomerProfiles, typeRedshift, typeS3, typeSAPOData, driver.ConnectorTypeCustom}),
		source(typeSalesforce, `{"Salesforce":{"oAuthScopes":["api","refresh_token","id"]}}`, everyMinute,
			append(commonDestinations(), typeEventBridge)),
		source("Servicenow", `{"ServiceNow":{}}`, everyMinute, commonDestinations()),
		source(typeSingular, `{"Singular":{}}`, everyHour, commonDestinations()),
		source("Slack", `{"Slack":{}}`, everyMinute, without(commonDestinations(), typeLookoutMetrics)),
		destination(typeSnowflake, `{"Snowflake":{}}`),
		source(typeTrendmicro, `{"Trendmicro":{}}`, everyHour, commonDestinations()),
		destination(typeUpsolver, `{"Upsolver":{}}`),
		source("Veeva", `{"Veeva":{}}`, everyMinute, commonDestinations()),
		source(typeZendesk, `{"Zendesk":{}}`, everyMinute, commonDestinations()),
	}

	for i := range out {
		c := &out[i]

		// These sources are destinations too.
		switch c.ConnectorType {
		case typeMarketo, typeS3, typeSAPOData, typeSalesforce, typeZendesk:
			c.CanUseAsDestination = true
		}

		switch c.ConnectorType {
		case typeSAPOData, typeSalesforce, typeSingular, typeSnowflake, typeTrendmicro:
			c.IsPrivateLinkEnabled = true
		}

		if c.ConnectorType == typeSalesforce {
			c.SupportedTriggerTypes = append(c.SupportedTriggerTypes, driver.TriggerEvent)
		}
	}

	return out
}

// awsCustomConnectorLabels are labels of connectors AWS itself provides
// under the CustomConnector type. Users name them by label and never
// register them, so a profile for one needs no RegisterConnector first.
// AWS does not publish the labels; these are the ones its own connector
// descriptions and CLI examples use (the application name, no spaces),
// plus the custom connectors in its cdk-appflow library.
func awsCustomConnectorLabels() []string {
	return []string{
		"AmazonRDSPostgreSQL", "Asana", "GitHub", "GoogleAds",
		"GoogleAnalytics4", "GoogleBigQuery", "HubSpot", "JDBCsmall",
		"Mailchimp", "MicrosoftDynamics365", "MicrosoftSharePointOnline",
		"SalesforceMarketingCloud",
	}
}

// isAWSCustomConnector reports whether label names a connector AWS
// provides under the CustomConnector type.
func isAWSCustomConnector(label string) bool {
	return slices.Contains(awsCustomConnectorLabels(), label)
}

// builtinConnector returns the AppFlow-provided connector of the given type.
func builtinConnector(connectorType string) (driver.ConnectorConfiguration, bool) {
	all := builtinConnectors()
	for i := range all {
		if all[i].ConnectorType == connectorType {
			return all[i], true
		}
	}

	return driver.ConnectorConfiguration{}, false
}
