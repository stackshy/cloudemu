package driver

import (
	"encoding/json"
	"time"
)

// Connector constants shared by the provider and the wire layer.
const (
	// ConnectorTypeCustom is the connector type of a Lambda-based connector.
	ConnectorTypeCustom = "CustomConnector"
	// ProvisioningTypeLambda is the only connector provisioning type.
	ProvisioningTypeLambda = "LAMBDA"
)

// ConnectorConfiguration describes a connector: one AppFlow provides, or a custom
// connector registered in the account. The JSON names are those of the AppFlow
// ConnectorConfiguration type.
type ConnectorConfiguration struct {
	ConnectorType        string `json:"connectorType"`
	ConnectorArn         string `json:"connectorArn,omitempty"`
	ConnectorLabel       string `json:"connectorLabel,omitempty"`
	ConnectorName        string `json:"connectorName,omitempty"`
	ConnectorDescription string `json:"connectorDescription,omitempty"`
	ConnectorOwner       string `json:"connectorOwner,omitempty"`
	ConnectorVersion     string `json:"connectorVersion,omitempty"`
	LogoURL              string `json:"logoURL,omitempty"`

	CanUseAsSource      bool     `json:"canUseAsSource"`
	CanUseAsDestination bool     `json:"canUseAsDestination"`
	ConnectorModes      []string `json:"connectorModes,omitempty"`

	IsPrivateLinkEnabled             bool `json:"isPrivateLinkEnabled"`
	IsPrivateLinkEndpointURLRequired bool `json:"isPrivateLinkEndpointUrlRequired"`

	SupportedAPIVersions           []string `json:"supportedApiVersions,omitempty"`
	SupportedDestinationConnectors []string `json:"supportedDestinationConnectors,omitempty"`
	SupportedOperators             []string `json:"supportedOperators,omitempty"`
	SupportedSchedulingFrequencies []string `json:"supportedSchedulingFrequencies,omitempty"`
	SupportedTriggerTypes          []string `json:"supportedTriggerTypes,omitempty"`
	SupportedWriteOperations       []string `json:"supportedWriteOperations,omitempty"`

	// ConnectorMetadata is the connectorMetadata union, e.g. {"S3":{}}.
	ConnectorMetadata         json.RawMessage           `json:"connectorMetadata,omitempty"`
	AuthenticationConfig      *AuthenticationConfig     `json:"authenticationConfig,omitempty"`
	ConnectorRuntimeSettings  []ConnectorRuntimeSetting `json:"connectorRuntimeSettings,omitempty"`
	ConnectorProvisioningType string                    `json:"connectorProvisioningType,omitempty"`
	ProvisioningConfig        *ProvisioningConfig       `json:"connectorProvisioningConfig,omitempty"`

	RegisteredAt time.Time `json:"registeredAt,omitzero"`
	RegisteredBy string    `json:"registeredBy,omitempty"`
}

// ProvisioningConfig says how a custom connector is provisioned.
type ProvisioningConfig struct {
	Lambda *LambdaProvisioningConfig `json:"lambda,omitempty"`
}

// LambdaProvisioningConfig names the function behind a custom connector.
type LambdaProvisioningConfig struct {
	LambdaArn string `json:"lambdaArn"`
}

// AuthenticationConfig is the authentication a custom connector declares.
type AuthenticationConfig struct {
	IsBasicAuthSupported  bool               `json:"isBasicAuthSupported"`
	IsAPIKeyAuthSupported bool               `json:"isApiKeyAuthSupported"`
	IsOAuth2Supported     bool               `json:"isOAuth2Supported"`
	IsCustomAuthSupported bool               `json:"isCustomAuthSupported"`
	OAuth2Defaults        *OAuth2Defaults    `json:"oAuth2Defaults,omitempty"`
	CustomAuthConfigs     []CustomAuthConfig `json:"customAuthConfigs,omitempty"`
}

// OAuth2Defaults are the OAuth 2.0 defaults of a custom connector.
type OAuth2Defaults struct {
	AuthCodeURLs              []string        `json:"authCodeUrls,omitempty"`
	TokenURLs                 []string        `json:"tokenUrls,omitempty"`
	OAuthScopes               []string        `json:"oauthScopes,omitempty"`
	OAuth2GrantTypesSupported []string        `json:"oauth2GrantTypesSupported,omitempty"`
	OAuth2CustomProperties    []AuthParameter `json:"oauth2CustomProperties,omitempty"`
}

// CustomAuthConfig is a custom authentication scheme of a custom connector.
type CustomAuthConfig struct {
	CustomAuthenticationType string          `json:"customAuthenticationType"`
	AuthParameters           []AuthParameter `json:"authParameters,omitempty"`
}

// AuthParameter is a value a custom connector needs to authenticate. Type is set
// only for OAuth 2.0 custom properties.
type AuthParameter struct {
	Key                     string   `json:"key"`
	Label                   string   `json:"label,omitempty"`
	Description             string   `json:"description,omitempty"`
	Type                    string   `json:"type,omitempty"`
	IsRequired              bool     `json:"isRequired"`
	IsSensitiveField        bool     `json:"isSensitiveField"`
	ConnectorSuppliedValues []string `json:"connectorSuppliedValues,omitempty"`
}

// ConnectorRuntimeSetting is a setting a custom connector needs at run time.
type ConnectorRuntimeSetting struct {
	Key                           string   `json:"key"`
	DataType                      string   `json:"dataType,omitempty"`
	Label                         string   `json:"label,omitempty"`
	Description                   string   `json:"description,omitempty"`
	Scope                         string   `json:"scope,omitempty"`
	IsRequired                    bool     `json:"isRequired"`
	ConnectorSuppliedValueOptions []string `json:"connectorSuppliedValueOptions,omitempty"`
}

// RegisterConnectorInput is the input to RegisterConnector.
type RegisterConnectorInput struct {
	ConnectorLabel   string
	ProvisioningType string
	LambdaArn        string
	Description      string
	ClientToken      string
}

// UpdateConnectorRegistrationInput is the input to UpdateConnectorRegistration.
// An empty LambdaArn keeps the current function and re-reads its configuration; a
// nil Description keeps the current one.
type UpdateConnectorRegistrationInput struct {
	ConnectorLabel string
	LambdaArn      string
	Description    *string
}

// ListConnectorEntitiesInput is the input to ListConnectorEntities.
type ListConnectorEntitiesInput struct {
	ConnectorProfileName string
	ConnectorType        string
	APIVersion           string
	EntitiesPath         string
	Page                 Page
}

// DescribeConnectorEntityInput is the input to DescribeConnectorEntity.
type DescribeConnectorEntityInput struct {
	ConnectorEntityName  string
	ConnectorProfileName string
	ConnectorType        string
	APIVersion           string
}

// ConnectorEntity is an object a connector can read or write.
type ConnectorEntity struct {
	Name              string `json:"name"`
	Label             string `json:"label,omitempty"`
	HasNestedEntities bool   `json:"hasNestedEntities"`
}

// ConnectorEntityField is a field of a connector entity, in the JSON shape of the
// AppFlow ConnectorEntityField type.
type ConnectorEntityField struct {
	Identifier                string                      `json:"identifier"`
	Label                     string                      `json:"label,omitempty"`
	Description               string                      `json:"description,omitempty"`
	DefaultValue              string                      `json:"defaultValue,omitempty"`
	IsPrimaryKey              bool                        `json:"isPrimaryKey"`
	IsDeprecated              bool                        `json:"isDeprecated"`
	CustomProperties          map[string]string           `json:"customProperties,omitempty"`
	SourceProperties          *SourceFieldProperties      `json:"sourceProperties,omitempty"`
	DestinationProperties     *DestinationFieldProperties `json:"destinationProperties,omitempty"`
	SupportedFieldTypeDetails SupportedFieldTypeDetails   `json:"supportedFieldTypeDetails"`
}

// SourceFieldProperties apply to a field read from a source.
type SourceFieldProperties struct {
	IsRetrievable                         bool `json:"isRetrievable"`
	IsQueryable                           bool `json:"isQueryable"`
	IsTimestampFieldForIncrementalQueries bool `json:"isTimestampFieldForIncrementalQueries"`
}

// DestinationFieldProperties apply to a field written to a destination.
type DestinationFieldProperties struct {
	IsCreatable              bool     `json:"isCreatable"`
	IsDefaultedOnCreate      bool     `json:"isDefaultedOnCreate"`
	IsNullable               bool     `json:"isNullable"`
	IsUpdatable              bool     `json:"isUpdatable"`
	IsUpsertable             bool     `json:"isUpsertable"`
	SupportedWriteOperations []string `json:"supportedWriteOperations,omitempty"`
}

// SupportedFieldTypeDetails wraps the first version of the field type details.
type SupportedFieldTypeDetails struct {
	V1 FieldTypeDetails `json:"v1"`
}

// FieldTypeDetails is the type of a field and the values and filters it accepts.
type FieldTypeDetails struct {
	FieldType           string      `json:"fieldType"`
	FilterOperators     []string    `json:"filterOperators"`
	FieldLengthRange    *FieldRange `json:"fieldLengthRange,omitempty"`
	FieldValueRange     *FieldRange `json:"fieldValueRange,omitempty"`
	SupportedDateFormat string      `json:"supportedDateFormat,omitempty"`
	SupportedValues     []string    `json:"supportedValues,omitempty"`
	ValueRegexPattern   string      `json:"valueRegexPattern,omitempty"`
}

// FieldRange bounds a field's length or value.
type FieldRange struct {
	Minimum float64 `json:"minimum"`
	Maximum float64 `json:"maximum"`
}
