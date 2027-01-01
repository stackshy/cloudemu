package appflow

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/appflow/driver"
)

// Request types of the AppFlow custom connector protocol, as the Custom Connector
// SDKs (awslabs/aws-appflow-custom-connector-python and -java) define them.
const (
	requestDescribeConfiguration = "DescribeConnectorConfigurationRequest"
	requestListEntities          = "ListEntitiesRequest"
	requestDescribeEntity        = "DescribeEntityRequest"

	connectorLocale = "en-US"

	modeSource      = "SOURCE"
	modeDestination = "DESTINATION"
)

// LambdaInvoker runs a custom connector's function and returns its response. The
// AWS Lambda mock satisfies it.
type LambdaInvoker interface {
	InvokeSync(ctx context.Context, functionARN string, payload []byte) (output []byte, functionError string, err error)
}

// SetLambdaInvoker wires the Lambda backend custom connectors run on. With none
// wired a connector can be registered but not describe itself.
func (m *Mock) SetLambdaInvoker(i LambdaInvoker) {
	m.lambda = i
}

// connectorReply is the part of a connector response that says how it went.
type connectorReply struct {
	Type         string `json:"type"`
	IsSuccess    *bool  `json:"isSuccess"`
	ErrorDetails *struct {
		ErrorCode    string `json:"errorCode"`
		ErrorMessage string `json:"errorMessage"`
	} `json:"errorDetails"`
}

// callConnector sends one protocol request to a connector's function and decodes
// the response into out. ran is false when the function's code did not run: Lambda
// without a function engine echoes the request back.
func (m *Mock) callConnector(ctx context.Context, lambdaArn, requestType string, req map[string]any, out any) (ran bool, err error) {
	if m.lambda == nil {
		return false, nil
	}

	req["type"] = requestType

	payload, err := json.Marshal(req)
	if err != nil {
		return false, connectorFailure("encode %s: %v", requestType, err)
	}

	raw, err := m.invokeConnector(ctx, lambdaArn, payload)
	if err != nil {
		return false, err
	}

	var reply connectorReply
	if json.Unmarshal(raw, &reply) != nil {
		return true, connectorFailure("connector function %s returned an invalid response", lambdaArn)
	}

	if reply.IsSuccess == nil && reply.Type == requestType {
		return false, nil
	}

	if reply.IsSuccess == nil || !*reply.IsSuccess {
		return true, replyFailure(lambdaArn, &reply)
	}

	if json.Unmarshal(raw, out) != nil {
		return true, connectorFailure("connector function %s returned an invalid response", lambdaArn)
	}

	return true, nil
}

// invokeConnector runs a connector's function and maps its failures.
func (m *Mock) invokeConnector(ctx context.Context, lambdaArn string, payload []byte) ([]byte, error) {
	raw, fnErr, err := m.lambda.InvokeSync(ctx, lambdaArn, payload)

	switch {
	case cerrors.IsNotFound(err):
		return nil, notFound("Lambda function %s not found", lambdaArn)
	case err != nil:
		return nil, connectorFailure("invoke %s: %s", lambdaArn, cerrors.Message(err))
	case fnErr != "":
		return nil, connectorFailure("connector function %s failed: %s", lambdaArn, fnErr)
	}

	return raw, nil
}

func replyFailure(lambdaArn string, reply *connectorReply) error {
	if reply.ErrorDetails == nil {
		return connectorFailure("connector function %s reported a failure", lambdaArn)
	}

	return connectorFailure("%s: %s", reply.ErrorDetails.ErrorCode, reply.ErrorDetails.ErrorMessage)
}

// configurationReply is a DescribeConnectorConfigurationResponse.
type configurationReply struct {
	ConnectorOwner              string           `json:"connectorOwner"`
	ConnectorName               string           `json:"connectorName"`
	ConnectorVersion            string           `json:"connectorVersion"`
	ConnectorModes              []string         `json:"connectorModes"`
	AuthenticationConfig        *authConfigReply `json:"authenticationConfig"`
	SupportedAPIVersions        []string         `json:"supportedApiVersions"`
	ConnectorRuntimeSetting     []settingReply   `json:"connectorRuntimeSetting"`
	LogoURL                     string           `json:"logoURL"`
	OperatorsSupported          []string         `json:"operatorsSupported"`
	TriggerFrequenciesSupported []string         `json:"triggerFrequenciesSupported"`
	SupportedWriteOperations    []string         `json:"supportedWriteOperations"`
	SupportedTriggerTypes       []string         `json:"supportedTriggerTypes"`
}

type settingReply struct {
	Key                           string   `json:"key"`
	DataType                      string   `json:"dataType"`
	Required                      bool     `json:"required"`
	Label                         string   `json:"label"`
	Description                   string   `json:"description"`
	Scope                         string   `json:"scope"`
	ConnectorSuppliedValueOptions []string `json:"connectorSuppliedValueOptions"`
}

type authParameterReply struct {
	Key                     string   `json:"key"`
	Type                    string   `json:"type"`
	Required                bool     `json:"required"`
	Label                   string   `json:"label"`
	Description             string   `json:"description"`
	SensitiveField          bool     `json:"sensitiveField"`
	ConnectorSuppliedValues []string `json:"connectorSuppliedValues"`
}

type authConfigReply struct {
	IsBasicAuthSupported  bool `json:"isBasicAuthSupported"`
	IsAPIKeyAuthSupported bool `json:"isApiKeyAuthSupported"`
	IsOAuth2Supported     bool `json:"isOAuth2Supported"`
	IsCustomAuthSupported bool `json:"isCustomAuthSupported"`
	OAuth2Defaults        *struct {
		AuthURL                   []string             `json:"authURL"`
		TokenURL                  []string             `json:"tokenURL"`
		OAuthScopes               []string             `json:"oAuthScopes"`
		OAuth2GrantTypesSupported []string             `json:"oAuth2GrantTypesSupported"`
		OAuth2CustomProperties    []authParameterReply `json:"oAuth2CustomProperties"`
	} `json:"oAuth2Defaults"`
	CustomAuthConfig []struct {
		AuthenticationType string               `json:"authenticationType"`
		AuthParameters     []authParameterReply `json:"authParameters"`
	} `json:"customAuthConfig"`
}

// describeCustomConnector asks a function for its connector configuration. When
// the function's code cannot run, only the provisioning details are known.
func (m *Mock) describeCustomConnector(ctx context.Context, lambdaArn string) (driver.ConnectorConfiguration, error) {
	var reply configurationReply

	_, err := m.callConnector(ctx, lambdaArn, requestDescribeConfiguration, map[string]any{"locale": connectorLocale}, &reply)
	if err != nil {
		return driver.ConnectorConfiguration{}, err
	}

	settings := make([]driver.ConnectorRuntimeSetting, 0, len(reply.ConnectorRuntimeSetting))
	for _, s := range reply.ConnectorRuntimeSetting {
		settings = append(settings, driver.ConnectorRuntimeSetting{
			Key: s.Key, DataType: s.DataType, Label: s.Label, Description: s.Description, Scope: s.Scope,
			IsRequired: s.Required, ConnectorSuppliedValueOptions: s.ConnectorSuppliedValueOptions,
		})
	}

	return driver.ConnectorConfiguration{
		ConnectorType:                  driver.ConnectorTypeCustom,
		ConnectorName:                  reply.ConnectorName,
		ConnectorOwner:                 reply.ConnectorOwner,
		ConnectorVersion:               reply.ConnectorVersion,
		LogoURL:                        reply.LogoURL,
		ConnectorModes:                 reply.ConnectorModes,
		CanUseAsSource:                 slices.Contains(reply.ConnectorModes, modeSource),
		CanUseAsDestination:            slices.Contains(reply.ConnectorModes, modeDestination),
		SupportedAPIVersions:           reply.SupportedAPIVersions,
		SupportedOperators:             reply.OperatorsSupported,
		SupportedSchedulingFrequencies: reply.TriggerFrequenciesSupported,
		SupportedTriggerTypes:          triggerTypes(reply.SupportedTriggerTypes),
		SupportedWriteOperations:       reply.SupportedWriteOperations,
		AuthenticationConfig:           reply.AuthenticationConfig.toDriver(),
		ConnectorRuntimeSettings:       settings,
		ConnectorProvisioningType:      driver.ProvisioningTypeLambda,
		ProvisioningConfig:             &driver.ProvisioningConfig{Lambda: &driver.LambdaProvisioningConfig{LambdaArn: lambdaArn}},
	}, nil
}

// triggerTypes maps the protocol's trigger names (SCHEDULED, ONDEMAND) to the API's.
func triggerTypes(in []string) []string {
	var out []string

	for _, t := range in {
		for _, known := range []string{driver.TriggerScheduled, driver.TriggerOnDemand, driver.TriggerEvent} {
			if strings.EqualFold(t, known) {
				out = append(out, known)
			}
		}
	}

	return out
}

func (a *authConfigReply) toDriver() *driver.AuthenticationConfig {
	if a == nil {
		return nil
	}

	out := &driver.AuthenticationConfig{
		IsBasicAuthSupported:  a.IsBasicAuthSupported,
		IsAPIKeyAuthSupported: a.IsAPIKeyAuthSupported,
		IsOAuth2Supported:     a.IsOAuth2Supported,
		IsCustomAuthSupported: a.IsCustomAuthSupported,
	}

	if d := a.OAuth2Defaults; d != nil {
		out.OAuth2Defaults = &driver.OAuth2Defaults{
			AuthCodeURLs: d.AuthURL, TokenURLs: d.TokenURL, OAuthScopes: d.OAuthScopes,
			OAuth2GrantTypesSupported: d.OAuth2GrantTypesSupported,
			OAuth2CustomProperties:    authParameters(d.OAuth2CustomProperties),
		}
	}

	for _, c := range a.CustomAuthConfig {
		out.CustomAuthConfigs = append(out.CustomAuthConfigs, driver.CustomAuthConfig{
			CustomAuthenticationType: c.AuthenticationType, AuthParameters: authParameters(c.AuthParameters),
		})
	}

	return out
}

func authParameters(in []authParameterReply) []driver.AuthParameter {
	out := make([]driver.AuthParameter, 0, len(in))
	for _, p := range in {
		out = append(out, driver.AuthParameter{
			Key: p.Key, Type: p.Type, Label: p.Label, Description: p.Description,
			IsRequired: p.Required, IsSensitiveField: p.SensitiveField, ConnectorSuppliedValues: p.ConnectorSuppliedValues,
		})
	}

	return out
}
