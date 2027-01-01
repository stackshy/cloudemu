package apigatewayv2

import (
	"context"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// CreateIntegration creates an Integration on an API.
func (m *Mock) CreateIntegration(
	_ context.Context, apiID string, in *driver.CreateIntegrationInput,
) (*driver.Integration, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Integration

	editErr := m.editAPI(ad, func(ad *apiData) error {
		ig := &driver.Integration{
			IntegrationID: genID(), IntegrationType: in.IntegrationType,
			IntegrationURI:       in.IntegrationURI,
			IntegrationMethod:    in.IntegrationMethod,
			ConnectionType:       orDefault(in.ConnectionType, defaultConnectionType),
			PayloadFormatVersion: orDefault(in.PayloadFormatVersion, defaultPayloadFormat),
			TimeoutInMillis:      integrationTimeout(ad, in.TimeoutInMillis),
			Description:          in.Description,
			RequestParameters:    copyStrMap(in.RequestParameters),
			CredentialsArn:       in.CredentialsArn,

			RequestTemplates:            copyStrMap(in.RequestTemplates),
			TemplateSelectionExpression: in.TemplateSelectionExpression,
			PassthroughBehavior:         in.PassthroughBehavior,

			ConnectionID: in.ConnectionID, ContentHandlingStrategy: in.ContentHandlingStrategy,
			TLSConfig: copyTLS(in.TLSConfig), IntegrationSubtype: in.IntegrationSubtype,
		}

		if err := m.validateIntegrationFull(ad.api.ProtocolType, ig); err != nil {
			return err
		}

		ad.integrations[ig.IntegrationID] = ig
		m.autoDeploy(ad)

		out := copyIntegration(ig)

		result = &out

		return nil
	})

	return result, editErr
}

// integrationTimeout returns the requested timeout, or the protocol default
// (30s HTTP, 29s WebSocket) when unset.
func integrationTimeout(ad *apiData, requested int) int {
	if requested != 0 {
		return requested
	}

	if ad.api.ProtocolType == driver.ProtocolWebSocket {
		return defaultWebSocketTimeoutMillis
	}

	return defaultHTTPTimeoutMillis
}

// GetIntegration returns a single Integration.
func (m *Mock) GetIntegration(_ context.Context, apiID, integrationID string) (*driver.Integration, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	ig, ok := ad.integrations[integrationID]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Invalid integration identifier specified %s", integrationID)
	}

	out := copyIntegration(ig)

	return &out, nil
}

// GetIntegrations lists one page of an API's Integrations, ordered by id.
func (m *Mock) GetIntegrations(
	_ context.Context, apiID string, page *driver.PageInput,
) ([]driver.Integration, string, error) {
	return listPage(m, apiID, func(ad *apiData) map[string]*driver.Integration { return ad.integrations }, copyIntegration,
		func(a, b driver.Integration) bool { return a.IntegrationID < b.IntegrationID }, page)
}

// UpdateIntegration applies the non-nil fields of in to a stored Integration.
func (m *Mock) UpdateIntegration(
	_ context.Context, apiID, integrationID string, in *driver.UpdateIntegrationInput,
) (*driver.Integration, error) {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return nil, err
	}

	var result *driver.Integration

	editErr := m.editAPI(ad, func(ad *apiData) error {
		ig, ok := ad.integrations[integrationID]
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid integration identifier specified %s", integrationID)
		}

		next := copyIntegration(ig)
		setString(&next.IntegrationType, in.IntegrationType)
		setString(&next.IntegrationURI, in.IntegrationURI)
		setString(&next.IntegrationMethod, in.IntegrationMethod)
		setString(&next.ConnectionType, in.ConnectionType)
		setString(&next.PayloadFormatVersion, in.PayloadFormatVersion)
		setString(&next.Description, in.Description)
		setString(&next.CredentialsArn, in.CredentialsArn)
		setString(&next.TemplateSelectionExpression, in.TemplateSelectionExpression)
		setString(&next.PassthroughBehavior, in.PassthroughBehavior)
		setString(&next.ConnectionID, in.ConnectionID)
		setString(&next.ContentHandlingStrategy, in.ContentHandlingStrategy)
		setString(&next.IntegrationSubtype, in.IntegrationSubtype)

		if in.TLSConfig != nil {
			next.TLSConfig = copyTLS(in.TLSConfig)
		}

		if in.RequestTemplates != nil {
			next.RequestTemplates = copyStrMap(in.RequestTemplates)
		}

		if in.TimeoutInMillis != nil {
			next.TimeoutInMillis = *in.TimeoutInMillis
		}

		if in.RequestParameters != nil {
			next.RequestParameters = copyStrMap(in.RequestParameters)
		}

		if err := m.validateIntegrationFull(ad.api.ProtocolType, &next); err != nil {
			return err
		}

		*ig = next

		m.autoDeploy(ad)

		out := copyIntegration(ig)

		result = &out

		return nil
	})

	return result, editErr
}

// DeleteIntegration removes an Integration.
func (m *Mock) DeleteIntegration(_ context.Context, apiID, integrationID string) error {
	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	return m.editAPI(ad, func(ad *apiData) error {
		ig, ok := ad.integrations[integrationID]
		if !ok {
			return cerrors.Newf(cerrors.NotFound, "Invalid integration identifier specified %s", integrationID)
		}

		if ig.APIGatewayManaged {
			return badRequest("Cannot delete an integration managed by API Gateway")
		}

		delete(ad.integrations, integrationID)
		delete(ad.integrationResps, integrationID)
		m.autoDeploy(ad)

		return nil
	})
}

// copyIntegration returns a deep copy of an Integration.
func copyIntegration(i *driver.Integration) driver.Integration {
	out := *i
	out.RequestParameters = copyStrMap(i.RequestParameters)
	out.RequestTemplates = copyStrMap(i.RequestTemplates)
	out.TLSConfig = copyTLS(i.TLSConfig)

	return out
}

func copyTLS(t *driver.TLSConfig) *driver.TLSConfig {
	if t == nil {
		return nil
	}

	out := *t

	return &out
}

// validateIntegrationFull applies the protocol rules plus the VPC link, TLS and
// content-handling checks.
func (m *Mock) validateIntegrationFull(protocol string, ig *driver.Integration) error {
	if err := validateIntegration(protocol, ig); err != nil {
		return err
	}

	if err := m.checkConnection(ig); err != nil {
		return err
	}

	if err := validateSubtype(protocol, ig); err != nil {
		return err
	}

	if ig.TLSConfig != nil && protocol != driver.ProtocolHTTP {
		return badRequest("TlsConfig is only supported for HTTP APIs")
	}

	switch ig.ContentHandlingStrategy {
	case "":
	case "CONVERT_TO_BINARY", "CONVERT_TO_TEXT":
		if protocol != driver.ProtocolWebSocket {
			return badRequest("ContentHandlingStrategy is only supported for WEBSOCKET APIs")
		}
	default:
		return badRequest("Invalid content handling strategy specified: %s", ig.ContentHandlingStrategy)
	}

	return nil
}

// integrationSubtypes are the AWS service actions an HTTP API AWS_PROXY
// integration can invoke directly.
//
//nolint:gochecknoglobals // read-only lookup table
var integrationSubtypes = map[string]bool{
	"EventBridge-PutEvents": true, "SQS-SendMessage": true, "SQS-ReceiveMessage": true, "SQS-DeleteMessage": true,
	"SQS-PurgeQueue": true, "AppConfig-GetConfiguration": true, "Kinesis-PutRecord": true,
	"StepFunctions-StartExecution": true, "StepFunctions-StartSyncExecution": true, "StepFunctions-StopExecution": true,
}

// validateSubtype checks an AWS service integration: HTTP API, AWS_PROXY, a
// known subtype, an IAM role and the request parameters that map the request.
func validateSubtype(protocol string, ig *driver.Integration) error {
	if ig.IntegrationSubtype == "" {
		return nil
	}

	if protocol != driver.ProtocolHTTP || ig.IntegrationType != driver.IntegrationAWSProxy {
		return badRequest("IntegrationSubtype is only supported for HTTP API AWS_PROXY integrations")
	}

	if !integrationSubtypes[ig.IntegrationSubtype] {
		return badRequest("Invalid integration subtype specified: %s", ig.IntegrationSubtype)
	}

	if ig.CredentialsArn == "" || len(ig.RequestParameters) == 0 {
		return badRequest("CredentialsArn and RequestParameters are required for the %s integration subtype", ig.IntegrationSubtype)
	}

	return nil
}
