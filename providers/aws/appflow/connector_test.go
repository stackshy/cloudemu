package appflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/appflow"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

const connectorLambda = "arn:aws:lambda:us-east-1:123456789012:function:conn"

// fakeLambda answers every request with reply, or echoes it when reply is empty,
// as the Lambda mock does without a function engine.
type fakeLambda struct {
	reply   string
	fnErr   string
	err     error
	request map[string]any
}

func (l *fakeLambda) InvokeSync(_ context.Context, _ string, payload []byte) ([]byte, string, error) {
	l.request = nil
	_ = json.Unmarshal(payload, &l.request)

	if l.reply == "" {
		return payload, l.fnErr, l.err
	}

	return []byte(l.reply), l.fnErr, l.err
}

const configReply = `{"isSuccess":true,"connectorOwner":"Owner","connectorName":"Name","connectorVersion":"1.0",
"connectorModes":["SOURCE"],"supportedApiVersions":["v51.0","v52.0"],"logoURL":null,"errorDetails":null,
"operatorsSupported":["EQUAL_TO"],"triggerFrequenciesSupported":["DAILY"],"supportedWriteOperations":["INSERT"],
"supportedTriggerTypes":["SCHEDULED","ONDEMAND"],
"connectorRuntimeSetting":[{"key":"url","dataType":"String","required":true,"label":"URL","scope":"CONNECTOR_PROFILE"}],
"authenticationConfig":{"isBasicAuthSupported":false,"isApiKeyAuthSupported":true,"isOAuth2Supported":true,"isCustomAuthSupported":true,
"oAuth2Defaults":{"authURL":["https://a"],"tokenURL":["https://t"],"oAuthScopes":["api"],"oAuth2GrantTypesSupported":["AUTHORIZATION_CODE"],
"oAuth2CustomProperties":[{"key":"k","type":"AUTH_URL","required":true,"sensitiveField":true}]},
"customAuthConfig":[{"authenticationType":"sig","authParameters":[{"key":"p","required":true}]}]}}`

func withConnector(t *testing.T) (*appflow.Mock, *fakeLambda) {
	t.Helper()

	ctx := context.Background()
	m := newMock()
	l := &fakeLambda{reply: configReply}
	m.SetLambdaInvoker(l)

	_, err := m.RegisterConnector(ctx, &driver.RegisterConnectorInput{
		ConnectorLabel: "c1", ProvisioningType: "LAMBDA", LambdaArn: connectorLambda, Description: "first", ClientToken: "t1",
	})
	requireNoError(t, err)

	_, err = m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{
		ConnectorProfileName: "p1", ConnectorType: driver.ConnectorTypeCustom, ConnectorLabel: "c1",
		Extra: map[string]json.RawMessage{"connectorProfileConfig": json.RawMessage(
			`{"connectorProfileProperties":{"CustomConnector":{"profileProperties":{"url":"https://x"}}},
			"connectorProfileCredentials":{"CustomConnector":{"authenticationType":"APIKEY"}}}`)},
	})
	requireNoError(t, err)

	return m, l
}

func TestRegisterConnectorDescribesItself(t *testing.T) {
	ctx := context.Background()
	m, l := withConnector(t)

	if l.request["type"] != "DescribeConnectorConfigurationRequest" {
		t.Fatalf("request = %v", l.request)
	}

	c, err := m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "c1")
	requireNoError(t, err)

	if !strings.HasSuffix(c.ConnectorArn, ":connector/c1") || c.ConnectorName != "Name" || c.ConnectorDescription != "first" ||
		!c.CanUseAsSource || c.CanUseAsDestination || c.ConnectorProvisioningType != "LAMBDA" {
		t.Fatalf("connector = %+v", c)
	}

	if !slices.Equal(c.SupportedTriggerTypes, []string{"Scheduled", "OnDemand"}) {
		t.Errorf("trigger types = %v", c.SupportedTriggerTypes)
	}

	a := c.AuthenticationConfig
	if a == nil || !a.IsOAuth2Supported || a.OAuth2Defaults.TokenURLs[0] != "https://t" ||
		!a.OAuth2Defaults.OAuth2CustomProperties[0].IsSensitiveField || a.CustomAuthConfigs[0].AuthParameters[0].Key != "p" {
		t.Errorf("authentication = %+v", a)
	}

	if len(c.ConnectorRuntimeSettings) != 1 || !c.ConnectorRuntimeSettings[0].IsRequired {
		t.Errorf("settings = %+v", c.ConnectorRuntimeSettings)
	}

	// The result must not alias stored state.
	c.ConnectorModes[0] = "changed"
	c.AuthenticationConfig.OAuth2Defaults.TokenURLs[0] = "changed"

	again, err := m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "c1")
	requireNoError(t, err)

	if again.ConnectorModes[0] != "SOURCE" || again.AuthenticationConfig.OAuth2Defaults.TokenURLs[0] != "https://t" {
		t.Error("DescribeConnector aliases stored state")
	}
}

func TestRegisterConnectorErrors(t *testing.T) {
	ctx := context.Background()
	m, l := withConnector(t)
	base := driver.RegisterConnectorInput{ConnectorLabel: "c2", LambdaArn: connectorLambda}

	for _, tc := range []struct {
		name   string
		edit   func(*driver.RegisterConnectorInput)
		lambda fakeLambda
		want   string
	}{
		{"no label", func(in *driver.RegisterConnectorInput) { in.ConnectorLabel = "" }, fakeLambda{}, driver.ExValidation},
		{"bad label", func(in *driver.RegisterConnectorInput) { in.ConnectorLabel = "a b" }, fakeLambda{}, driver.ExValidation},
		{"bad type", func(in *driver.RegisterConnectorInput) { in.ProvisioningType = "ECS" }, fakeLambda{}, driver.ExValidation},
		{"no lambda", func(in *driver.RegisterConnectorInput) { in.LambdaArn = "" }, fakeLambda{}, driver.ExValidation},
		{"bad description", func(in *driver.RegisterConnectorInput) { in.Description = "a?" }, fakeLambda{}, driver.ExValidation},
		{"label taken", func(in *driver.RegisterConnectorInput) { in.ConnectorLabel = "c1" }, fakeLambda{reply: configReply}, driver.ExConflict},
		{"function missing", nil, fakeLambda{err: cerrors.New(cerrors.NotFound, "no")}, driver.ExResourceNotFound},
		{"invoke fails", nil, fakeLambda{err: errors.New("throttled")}, driver.ExConnectorServer},
		{"function raises", nil, fakeLambda{fnErr: "boom"}, driver.ExConnectorServer},
		{"not a connector", nil, fakeLambda{reply: `{"statusCode":200}`}, driver.ExConnectorServer},
		{"not JSON", nil, fakeLambda{reply: `oops`}, driver.ExConnectorServer},
		{"connector refuses", nil, fakeLambda{
			reply: `{"isSuccess":false,"errorDetails":{"errorCode":"ServerError","errorMessage":"down"}}`,
		}, driver.ExConnectorServer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			if tc.edit != nil {
				tc.edit(&in)
			}

			*l = tc.lambda
			_, err := m.RegisterConnector(ctx, &in)
			requireException(t, err, tc.want)
		})
	}

	if got, _, _ := m.ListConnectors(ctx, driver.Page{}); len(got) != 1 {
		t.Fatalf("failed registrations left %d connectors, want 1", len(got))
	}
}

func TestRegisterConnectorIdempotent(t *testing.T) {
	ctx := context.Background()
	m, _ := withConnector(t)
	in := driver.RegisterConnectorInput{ConnectorLabel: "c1", LambdaArn: connectorLambda, Description: "first", ClientToken: "t1"}

	arn, err := m.RegisterConnector(ctx, &in)
	requireNoError(t, err)

	if arn == "" {
		t.Fatal("a repeated call must return the connector ARN")
	}

	in.Description = "other"
	_, err = m.RegisterConnector(ctx, &in)
	requireException(t, err, driver.ExConflict)
}

func TestRegisterConnectorWithoutRunningCode(t *testing.T) {
	ctx := context.Background()
	m, l := withConnector(t)
	l.reply = ""

	_, err := m.RegisterConnector(ctx, &driver.RegisterConnectorInput{ConnectorLabel: "stub", LambdaArn: connectorLambda})
	requireNoError(t, err)

	c, err := m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "stub")
	requireNoError(t, err)

	if c.ConnectorName != "" || c.CanUseAsSource || c.ProvisioningConfig.Lambda.LambdaArn != connectorLambda {
		t.Fatalf("connector = %+v", c)
	}

	_, _, err = m.ListConnectorEntities(ctx, &driver.ListConnectorEntitiesInput{ConnectorProfileName: "p1"})
	requireException(t, err, driver.ExConnectorServer)
}

func TestUpdateConnectorRegistration(t *testing.T) {
	ctx := context.Background()
	m, l := withConnector(t)
	before, _ := m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "c1")

	l.reply = strings.Replace(configReply, `"1.0"`, `"2.0"`, 1)

	arn, err := m.UpdateConnectorRegistration(ctx, &driver.UpdateConnectorRegistrationInput{ConnectorLabel: "c1"})
	requireNoError(t, err)

	c, _ := m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "c1")
	if arn != before.ConnectorArn || c.ConnectorVersion != "2.0" || c.ConnectorDescription != "first" ||
		!c.RegisteredAt.Equal(before.RegisteredAt) {
		t.Fatalf("re-read connector = %+v", c)
	}

	desc := "second"
	_, err = m.UpdateConnectorRegistration(ctx, &driver.UpdateConnectorRegistrationInput{
		ConnectorLabel: "c1", LambdaArn: connectorLambda + "2", Description: &desc,
	})
	requireNoError(t, err)

	c, _ = m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "c1")
	if c.ProvisioningConfig.Lambda.LambdaArn != connectorLambda+"2" || c.ConnectorDescription != "second" {
		t.Fatalf("updated connector = %+v", c)
	}

	_, err = m.UpdateConnectorRegistration(ctx, &driver.UpdateConnectorRegistrationInput{ConnectorLabel: "nope"})
	requireException(t, err, driver.ExResourceNotFound)
}

func TestUnregisterConnector(t *testing.T) {
	ctx := context.Background()
	m, _ := withConnector(t)

	err := m.UnregisterConnector(ctx, "c1", false)
	requireException(t, err, driver.ExConflict)

	if !strings.Contains(err.Error(), "[p1]") {
		t.Errorf("error does not name the profile: %v", err)
	}

	requireNoError(t, m.UnregisterConnector(ctx, "c1", true))
	requireException(t, m.UnregisterConnector(ctx, "c1", true), driver.ExResourceNotFound)
	requireException(t, m.UnregisterConnector(ctx, "", true), driver.ExValidation)

	_, err = m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "c1")
	requireException(t, err, driver.ExResourceNotFound)
}

func TestConnectorEntities(t *testing.T) {
	ctx := context.Background()
	m, l := withConnector(t)

	l.reply = `{"isSuccess":true,"entities":[{"entityIdentifier":"Account","label":"Acc","hasNestedEntities":true}],"nextToken":"n2"}`

	got, next, err := m.ListConnectorEntities(ctx, &driver.ListConnectorEntitiesInput{
		ConnectorProfileName: "p1", EntitiesPath: "root", Page: driver.Page{NextToken: "n1", MaxResults: 5},
	})
	requireNoError(t, err)

	if e := got["Objects"]; next != "n2" || len(e) != 1 || e[0] != (driver.ConnectorEntity{Name: "Account", Label: "Acc", HasNestedEntities: true}) {
		t.Fatalf("entities = %+v, next %q", got, next)
	}

	cc, _ := l.request["connectorContext"].(map[string]any)
	creds, _ := cc["credentials"].(map[string]any)
	settings, _ := cc["connectorRuntimeSettings"].(map[string]any)

	if l.request["maxResult"] != float64(5) || l.request["nextToken"] != "n1" || l.request["entitiesPath"] != "root" ||
		cc["apiVersion"] != "v51.0" || creds["authenticationType"] != "ApiKey" || settings["url"] != "https://x" {
		t.Fatalf("request = %v", l.request)
	}

	l.reply = `{"isSuccess":true,"entityDefinition":{"entity":{"entityIdentifier":"Account"},"fields":[
		{"fieldName":"Id","dataType":"String","dataTypeLabel":"id","isPrimaryKey":true,"filterOperators":["EQUAL_TO"],
		"readProperties":{"isRetrievable":true,"isQueryable":null},"writeProperties":{"isUpsertable":true,"supportedWriteOperations":["UPSERT"]},
		"constraints":{"allowedLengthRange":{"minRange":1,"maxRange":18},"allowedValues":["a"]}},
		{"fieldName":"Raw","dataType":"Struct","constraints":null,"readProperties":null,"filterOperators":[]}]}}`

	fields, err := m.DescribeConnectorEntity(ctx, &driver.DescribeConnectorEntityInput{ConnectorEntityName: "Account", ConnectorProfileName: "p1"})
	requireNoError(t, err)

	if len(fields) != 2 || fields[1].SupportedFieldTypeDetails.V1.FieldType != "Struct" {
		t.Fatalf("fields = %+v", fields)
	}

	id := fields[0]
	if v1 := id.SupportedFieldTypeDetails.V1; v1.FieldType != "id" || v1.FieldLengthRange.Maximum != 18 || !id.IsPrimaryKey ||
		!id.SourceProperties.IsRetrievable || !id.DestinationProperties.IsUpsertable {
		t.Fatalf("field = %+v", id)
	}

	_, err = m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{ConnectorProfileName: "sf", ConnectorType: "Salesforce"})
	requireNoError(t, err)

	for _, tc := range []struct {
		profile, connectorType, want string
	}{
		{"", "", driver.ExValidation},
		{"", driver.ConnectorTypeCustom, driver.ExValidation},
		{"", "Bogus", driver.ExValidation},
		{"", "S3", driver.ExConnectorServer},
		{"sf", "", driver.ExConnectorServer},
		{"sf", "Slack", driver.ExValidation},
		{"nope", "", driver.ExResourceNotFound},
	} {
		_, _, err := m.ListConnectorEntities(ctx, &driver.ListConnectorEntitiesInput{ConnectorProfileName: tc.profile, ConnectorType: tc.connectorType})
		requireException(t, err, tc.want)
	}

	_, err = m.DescribeConnectorEntity(ctx, &driver.DescribeConnectorEntityInput{ConnectorProfileName: "p1"})
	requireException(t, err, driver.ExValidation)
}

func TestBuiltinConnectors(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	page, next, err := m.DescribeConnectors(ctx, nil, driver.Page{})
	requireNoError(t, err)

	rest, last, err := m.DescribeConnectors(ctx, nil, driver.Page{NextToken: next})
	requireNoError(t, err)

	// The API's connector types are these plus CustomConnector.
	if len(page) != 20 || len(rest) != 3 || last != "" {
		t.Fatalf("pages = %d + %d, last token %q", len(page), len(rest), last)
	}

	mk, _, err := m.DescribeConnectors(ctx, []string{"Marketo"}, driver.Page{})
	requireNoError(t, err)

	if len(mk) != 1 || !slices.Equal(mk[0].SupportedSchedulingFrequencies, []string{"HOURLY", "DAILY", "WEEKLY", "MONTHLY", "ONCE"}) {
		t.Fatalf("Marketo = %+v", mk)
	}

	sf, err := m.DescribeConnector(ctx, "Salesforce", "")
	requireNoError(t, err)

	if !sf.IsPrivateLinkEnabled || !slices.Contains(sf.SupportedTriggerTypes, "Event") ||
		!slices.Contains(sf.SupportedDestinationConnectors, "EventBridge") {
		t.Fatalf("Salesforce = %+v", sf)
	}

	_, _, err = m.DescribeConnectors(ctx, []string{"Bogus"}, driver.Page{})
	requireException(t, err, driver.ExValidation)

	_, _, err = m.DescribeConnectors(ctx, nil, driver.Page{MaxResults: 101})
	requireException(t, err, driver.ExValidation)

	_, err = m.DescribeConnector(ctx, driver.ConnectorTypeCustom, "")
	requireException(t, err, driver.ExValidation)

	_, err = m.DescribeConnector(ctx, "Bogus", "")
	requireException(t, err, driver.ExValidation)
}

func TestCreateConnectorProfileRequiresRegisteredCustomConnector(t *testing.T) {
	ctx := context.Background()
	m, _ := withConnector(t)

	// A label that was never registered is refused the way AWS refuses it,
	// and no profile is stored.
	_, err := m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{
		ConnectorProfileName: "ghost", ConnectorType: driver.ConnectorTypeCustom, ConnectorLabel: "never-registered",
	})
	requireException(t, err, driver.ExResourceNotFound)

	profiles, _, err := m.DescribeConnectorProfiles(ctx, []string{"ghost"}, "", driver.Page{})
	requireNoError(t, err)

	if len(profiles) != 0 {
		t.Fatalf("unregistered custom connector left a profile behind: %+v", profiles)
	}

	// A CustomConnector profile without a label is refused too.
	_, err = m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{
		ConnectorProfileName: "nolabel", ConnectorType: driver.ConnectorTypeCustom,
	})
	requireException(t, err, driver.ExValidation)

	// A connector AWS provides under CustomConnector needs no registration:
	// its label alone creates the profile.
	_, err = m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{
		ConnectorProfileName: "hubspot", ConnectorType: driver.ConnectorTypeCustom, ConnectorLabel: "HubSpot",
	})
	requireNoError(t, err)

	// The same holds for the custom connectors in AWS's cdk-appflow library.
	_, err = m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{
		ConnectorProfileName: "sharepoint", ConnectorType: driver.ConnectorTypeCustom,
		ConnectorLabel: "MicrosoftSharePointOnline",
	})
	requireNoError(t, err)

	// The registered label from withConnector still works, as does a
	// built-in connector type with no label.
	_, err = m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{
		ConnectorProfileName: "p2", ConnectorType: driver.ConnectorTypeCustom, ConnectorLabel: "c1",
	})
	requireNoError(t, err)

	_, err = m.CreateConnectorProfile(ctx, &driver.CreateConnectorProfileInput{
		ConnectorProfileName: "sf2", ConnectorType: "Salesforce",
	})
	requireNoError(t, err)
}
