package appflow

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

const (
	// maxEntityPageSize and defaultEntityPageSize bound a page of entities; the
	// default is the one the Custom Connector SDKs use.
	maxEntityPageSize     = 10000
	defaultEntityPageSize = 1000

	// entityGroup is the group custom connector entities are listed under.
	entityGroup = "Objects"
)

// customEndpoint is what a request to a custom connector's function needs.
type customEndpoint struct {
	lambdaArn string
	context   map[string]any
}

// resolveEndpoint finds the function that serves an entity request. Entities of
// the connectors AppFlow provides live in the SaaS application or AWS service
// itself, which the emulator does not connect to, so those requests fail the way
// an unreachable connector endpoint does.
func (m *Mock) resolveEndpoint(profileName, connectorType, apiVersion string) (*customEndpoint, error) {
	if profileName == "" {
		return nil, withoutProfile(connectorType)
	}

	p, ok := m.profiles.Get(profileName)
	if !ok {
		return nil, notFound("connector profile %s not found", profileName)
	}

	if connectorType != "" && connectorType != p.ConnectorType {
		return nil, validation("connector profile %s is not of type %s", profileName, connectorType)
	}

	if p.ConnectorType != driver.ConnectorTypeCustom {
		return nil, unreachable(p.ConnectorType)
	}

	rec, ok := m.connectors.Get(p.ConnectorLabel)
	if !ok {
		return nil, notFound("connector %s not found", p.ConnectorLabel)
	}

	if apiVersion == "" && len(rec.Config.SupportedAPIVersions) > 0 {
		apiVersion = rec.Config.SupportedAPIVersions[0]
	}

	return &customEndpoint{lambdaArn: rec.lambdaArn(), context: connectorContext(&p, apiVersion)}, nil
}

// withoutProfile is the error for an entity request that names no profile: only
// AppFlow-provided connectors can be asked for without one.
func withoutProfile(connectorType string) error {
	if connectorType == "" || connectorType == driver.ConnectorTypeCustom {
		return validation("connectorProfileName is required")
	}

	return unreachable(connectorType)
}

func unreachable(connectorType string) error {
	if _, ok := builtinConnector(connectorType); !ok {
		return validation("invalid connectorType: %q", connectorType)
	}

	return connectorFailure("cloudemu does not connect to %s, so its entities are not available", connectorType)
}

// connectorContext builds the ConnectorContext a function receives: the profile's
// settings and a reference to its credentials.
func connectorContext(p *driver.ConnectorProfile, apiVersion string) map[string]any {
	var cfg struct {
		Properties struct {
			Custom struct {
				ProfileProperties map[string]string `json:"profileProperties"`
			} `json:"CustomConnector"`
		} `json:"connectorProfileProperties"`
		Credentials struct {
			Custom struct {
				AuthenticationType string `json:"authenticationType"`
			} `json:"CustomConnector"`
		} `json:"connectorProfileCredentials"`
	}

	// The block is stored as sent; one that does not parse adds no settings.
	_ = json.Unmarshal(p.Extra["connectorProfileConfig"], &cfg)

	out := map[string]any{"apiVersion": apiVersion, "connectorRuntimeSettings": cfg.Properties.Custom.ProfileProperties}

	if t := protocolAuthType(cfg.Credentials.Custom.AuthenticationType); t != "" {
		out["credentials"] = map[string]any{"secretArn": p.CredentialsArn, "authenticationType": t}
	}

	return out
}

// protocolAuthType maps an API authentication type to its protocol name.
func protocolAuthType(apiType string) string {
	switch apiType {
	case "OAUTH2":
		return "OAuth2"
	case "APIKEY":
		return "ApiKey"
	case "BASIC":
		return "BasicAuth"
	case "CUSTOM":
		return "CustomAuth"
	default:
		return ""
	}
}

// callEndpoint sends a request that needs the function's code to really run.
func (m *Mock) callEndpoint(ctx context.Context, ep *customEndpoint, requestType string, req map[string]any, out any) error {
	req["connectorContext"] = ep.context

	ran, err := m.callConnector(ctx, ep.lambdaArn, requestType, req, out)
	if err != nil {
		return err
	}

	if !ran {
		return connectorFailure("the code of connector function %s is not running; enable a Lambda function engine", ep.lambdaArn)
	}

	return nil
}

// ListConnectorEntities lists the entities of a custom connector, as its function
// reports them.
func (m *Mock) ListConnectorEntities(ctx context.Context,
	in *driver.ListConnectorEntitiesInput) (entities map[string][]driver.ConnectorEntity, nextToken string, err error) {
	if in.Page.MaxResults < 0 || in.Page.MaxResults > maxEntityPageSize {
		return nil, "", validation("maxResults must be between 1 and %d", maxEntityPageSize)
	}

	ep, err := m.resolveEndpoint(in.ConnectorProfileName, in.ConnectorType, in.APIVersion)
	if err != nil {
		return nil, "", err
	}

	req := map[string]any{"maxResult": defaultEntityPageSize}
	if in.Page.MaxResults > 0 {
		req["maxResult"] = in.Page.MaxResults
	}

	if in.EntitiesPath != "" {
		req["entitiesPath"] = in.EntitiesPath
	}

	if in.Page.NextToken != "" {
		req["nextToken"] = in.Page.NextToken
	}

	var reply struct {
		Entities []struct {
			EntityIdentifier  string `json:"entityIdentifier"`
			Label             string `json:"label"`
			HasNestedEntities bool   `json:"hasNestedEntities"`
		} `json:"entities"`
		NextToken string `json:"nextToken"`
	}

	if err := m.callEndpoint(ctx, ep, requestListEntities, req, &reply); err != nil {
		return nil, "", err
	}

	listed := make([]driver.ConnectorEntity, 0, len(reply.Entities))
	for _, e := range reply.Entities {
		listed = append(listed, driver.ConnectorEntity{
			Name: e.EntityIdentifier, Label: e.Label, HasNestedEntities: e.HasNestedEntities,
		})
	}

	return map[string][]driver.ConnectorEntity{entityGroup: listed}, reply.NextToken, nil
}

// fieldReply is a FieldDefinition of the custom connector protocol.
type fieldReply struct {
	FieldName       string                             `json:"fieldName"`
	DataType        string                             `json:"dataType"`
	DataTypeLabel   string                             `json:"dataTypeLabel"`
	Label           string                             `json:"label"`
	Description     string                             `json:"description"`
	IsPrimaryKey    bool                               `json:"isPrimaryKey"`
	DefaultValue    string                             `json:"defaultValue"`
	IsDeprecated    bool                               `json:"isDeprecated"`
	ReadProperties  *driver.SourceFieldProperties      `json:"readProperties"`
	WriteProperties *driver.DestinationFieldProperties `json:"writeProperties"`
	FilterOperators []string                           `json:"filterOperators"`
	CustomProps     map[string]string                  `json:"customProperties"`
	Constraints     struct {
		AllowedLengthRange        *rangeReply `json:"allowedLengthRange"`
		AllowedValueRange         *rangeReply `json:"allowedValueRange"`
		AllowedValues             []string    `json:"allowedValues"`
		AllowedValuesRegexPattern string      `json:"allowedValuesRegexPattern"`
		AllowedDateFormat         string      `json:"allowedDateFormat"`
	} `json:"constraints"`
}

type rangeReply struct {
	MinRange float64 `json:"minRange"`
	MaxRange float64 `json:"maxRange"`
}

func (r *rangeReply) toDriver() *driver.FieldRange {
	if r == nil {
		return nil
	}

	return &driver.FieldRange{Minimum: r.MinRange, Maximum: r.MaxRange}
}

func (f *fieldReply) toDriver() driver.ConnectorEntityField {
	// dataTypeLabel is the application's own name for the type, which the protocol
	// defines as what the public API shows.
	fieldType := f.DataTypeLabel
	if fieldType == "" {
		fieldType = f.DataType
	}

	operators := f.FilterOperators
	if operators == nil {
		operators = []string{}
	}

	return driver.ConnectorEntityField{
		Identifier: f.FieldName, Label: f.Label, Description: f.Description, DefaultValue: f.DefaultValue,
		IsPrimaryKey: f.IsPrimaryKey, IsDeprecated: f.IsDeprecated, CustomProperties: f.CustomProps,
		SourceProperties: f.ReadProperties, DestinationProperties: f.WriteProperties,
		SupportedFieldTypeDetails: driver.SupportedFieldTypeDetails{V1: driver.FieldTypeDetails{
			FieldType:           fieldType,
			FilterOperators:     operators,
			FieldLengthRange:    f.Constraints.AllowedLengthRange.toDriver(),
			FieldValueRange:     f.Constraints.AllowedValueRange.toDriver(),
			SupportedDateFormat: f.Constraints.AllowedDateFormat,
			SupportedValues:     f.Constraints.AllowedValues,
			ValueRegexPattern:   f.Constraints.AllowedValuesRegexPattern,
		}},
	}
}

// DescribeConnectorEntity describes the fields of a custom connector's entity, as
// its function reports them.
func (m *Mock) DescribeConnectorEntity(ctx context.Context,
	in *driver.DescribeConnectorEntityInput) ([]driver.ConnectorEntityField, error) {
	if in.ConnectorEntityName == "" {
		return nil, validation("connectorEntityName is required")
	}

	ep, err := m.resolveEndpoint(in.ConnectorProfileName, in.ConnectorType, in.APIVersion)
	if err != nil {
		return nil, err
	}

	var reply struct {
		EntityDefinition struct {
			Fields []fieldReply `json:"fields"`
		} `json:"entityDefinition"`
	}

	req := map[string]any{"entityIdentifier": in.ConnectorEntityName}
	if err := m.callEndpoint(ctx, ep, requestDescribeEntity, req, &reply); err != nil {
		return nil, err
	}

	out := make([]driver.ConnectorEntityField, 0, len(reply.EntityDefinition.Fields))
	for i := range reply.EntityDefinition.Fields {
		out = append(out, reply.EntityDefinition.Fields[i].toDriver())
	}

	return out, nil
}
