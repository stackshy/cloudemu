package apigatewayv2

import "github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"

// vpcLinkRequest is the CreateVpcLink request body.
type vpcLinkRequest struct {
	Name             string            `json:"name"`
	SecurityGroupIDs []string          `json:"securityGroupIds"`
	SubnetIDs        []string          `json:"subnetIds"`
	Tags             map[string]string `json:"tags"`
}

// vpcLinkResponse is the VpcLink wire object.
type vpcLinkResponse struct {
	VpcLinkID        string            `json:"vpcLinkId"`
	Name             string            `json:"name"`
	SecurityGroupIDs []string          `json:"securityGroupIds"`
	SubnetIDs        []string          `json:"subnetIds"`
	Tags             map[string]string `json:"tags"`
	CreatedDate      string            `json:"createdDate"`
	VpcLinkStatus    string            `json:"vpcLinkStatus"`
	VpcLinkStatusMsg string            `json:"vpcLinkStatusMessage,omitempty"`
	VpcLinkVersion   string            `json:"vpcLinkVersion"`
}

func toVpcLinkResponse(l *driver.VpcLink) vpcLinkResponse {
	return vpcLinkResponse{
		VpcLinkID: l.VpcLinkID, Name: l.Name, SecurityGroupIDs: l.SecurityGroupIDs, SubnetIDs: l.SubnetIDs,
		Tags: tagsOrEmpty(l.Tags), CreatedDate: isoTime(l.CreatedDate), VpcLinkStatus: l.VpcLinkStatus,
		VpcLinkStatusMsg: l.VpcLinkStatusMsg, VpcLinkVersion: l.VpcLinkVersion,
	}
}

// domainConfigWire is the DomainNameConfiguration wire object.
type domainConfigWire struct {
	APIGatewayDomainName             string `json:"apiGatewayDomainName,omitempty"`
	CertificateARN                   string `json:"certificateArn,omitempty"`
	CertificateName                  string `json:"certificateName,omitempty"`
	CertificateUploadDate            string `json:"certificateUploadDate,omitempty"`
	DomainNameStatus                 string `json:"domainNameStatus,omitempty"`
	DomainNameStatusMessage          string `json:"domainNameStatusMessage,omitempty"`
	EndpointType                     string `json:"endpointType,omitempty"`
	HostedZoneID                     string `json:"hostedZoneId,omitempty"`
	IPAddressType                    string `json:"ipAddressType,omitempty"`
	OwnershipVerificationCertificate string `json:"ownershipVerificationCertificateArn,omitempty"`
	SecurityPolicy                   string `json:"securityPolicy,omitempty"`
}

type mutualTLSWire struct {
	TruststoreURI      string   `json:"truststoreUri,omitempty"`
	TruststoreVersion  string   `json:"truststoreVersion,omitempty"`
	TruststoreWarnings []string `json:"truststoreWarnings,omitempty"`
}

// domainRequest is the CreateDomainName request body.
type domainRequest struct {
	DomainName     string             `json:"domainName"`
	Configurations []domainConfigWire `json:"domainNameConfigurations"`
	MutualTLS      *mutualTLSWire     `json:"mutualTlsAuthentication"`
	RoutingMode    string             `json:"routingMode"`
	Tags           map[string]string  `json:"tags"`
}

// updateDomainRequest is the UpdateDomainName request body.
type updateDomainRequest struct {
	Configurations []domainConfigWire `json:"domainNameConfigurations"`
	MutualTLS      *mutualTLSWire     `json:"mutualTlsAuthentication"`
	RoutingMode    *string            `json:"routingMode"`
}

// domainResponse is the DomainName wire object.
type domainResponse struct {
	DomainName                    string             `json:"domainName"`
	DomainNameARN                 string             `json:"domainNameArn"`
	APIMappingSelectionExpression string             `json:"apiMappingSelectionExpression"`
	Configurations                []domainConfigWire `json:"domainNameConfigurations"`
	MutualTLS                     *mutualTLSWire     `json:"mutualTlsAuthentication,omitempty"`
	RoutingMode                   string             `json:"routingMode,omitempty"`
	Tags                          map[string]string  `json:"tags"`
}

func domainConfigsToDriver(in []domainConfigWire) []driver.DomainNameConfiguration {
	out := make([]driver.DomainNameConfiguration, 0, len(in))

	for i := range in {
		c := &in[i]
		out = append(out, driver.DomainNameConfiguration{
			CertificateARN: c.CertificateARN, CertificateName: c.CertificateName, EndpointType: c.EndpointType,
			IPAddressType: c.IPAddressType, SecurityPolicy: c.SecurityPolicy,
			OwnershipVerificationCertificate: c.OwnershipVerificationCertificate,
		})
	}

	return out
}

func mutualTLSToDriver(m *mutualTLSWire) *driver.MutualTLSAuthentication {
	if m == nil {
		return nil
	}

	return &driver.MutualTLSAuthentication{TruststoreURI: m.TruststoreURI, TruststoreVersion: m.TruststoreVersion}
}

func toDomainResponse(d *driver.DomainName) domainResponse {
	cfgs := make([]domainConfigWire, 0, len(d.Configurations))

	for i := range d.Configurations {
		c := &d.Configurations[i]
		cfgs = append(cfgs, domainConfigWire{
			APIGatewayDomainName: c.APIGatewayDomainName, CertificateARN: c.CertificateARN, CertificateName: c.CertificateName,
			CertificateUploadDate: isoTime(c.CertificateUploadDate), DomainNameStatus: c.DomainNameStatus,
			DomainNameStatusMessage: c.DomainNameStatusMessage, EndpointType: c.EndpointType, HostedZoneID: c.HostedZoneID,
			IPAddressType: c.IPAddressType, OwnershipVerificationCertificate: c.OwnershipVerificationCertificate,
			SecurityPolicy: c.SecurityPolicy,
		})
	}

	var mt *mutualTLSWire
	if d.MutualTLS != nil {
		mt = &mutualTLSWire{
			TruststoreURI: d.MutualTLS.TruststoreURI, TruststoreVersion: d.MutualTLS.TruststoreVersion,
			TruststoreWarnings: d.MutualTLS.TruststoreWarnings,
		}
	}

	return domainResponse{
		DomainName: d.DomainName, DomainNameARN: d.DomainNameARN, APIMappingSelectionExpression: d.APIMappingSelectionExpression,
		Configurations: cfgs, MutualTLS: mt, RoutingMode: d.RoutingMode, Tags: tagsOrEmpty(d.Tags),
	}
}

// mappingRequest is the CreateApiMapping / UpdateApiMapping request body.
type mappingRequest struct {
	APIID         *string `json:"apiId"`
	Stage         *string `json:"stage"`
	APIMappingKey *string `json:"apiMappingKey"`
}

// mappingResponse is the ApiMapping wire object.
type mappingResponse struct {
	APIMappingID  string `json:"apiMappingId"`
	APIMappingKey string `json:"apiMappingKey,omitempty"`
	APIID         string `json:"apiId"`
	Stage         string `json:"stage"`
}

func toMappingResponse(m *driver.APIMapping) mappingResponse {
	return mappingResponse{APIMappingID: m.APIMappingID, APIMappingKey: m.APIMappingKey, APIID: m.APIID, Stage: m.Stage}
}

// paramWire is a route parameter constraint.
type paramWire struct {
	Required bool `json:"required"`
}

func paramsToDriver(in map[string]paramWire) map[string]driver.ParamConstraint {
	if in == nil {
		return nil
	}

	out := make(map[string]driver.ParamConstraint, len(in))
	for k, v := range in {
		out[k] = driver.ParamConstraint{Required: v.Required}
	}

	return out
}

func paramsFromDriver(in map[string]driver.ParamConstraint) map[string]paramWire {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]paramWire, len(in))
	for k, v := range in {
		out[k] = paramWire{Required: v.Required}
	}

	return out
}

// routeResponseRequest is the CreateRouteResponse / UpdateRouteResponse body.
type routeResponseRequest struct {
	RouteResponseKey         *string              `json:"routeResponseKey"`
	ModelSelectionExpression *string              `json:"modelSelectionExpression"`
	ResponseModels           map[string]string    `json:"responseModels"`
	ResponseParameters       map[string]paramWire `json:"responseParameters"`
}

// routeResponseWire is the RouteResponse wire object.
type routeResponseWire struct {
	RouteResponseID          string               `json:"routeResponseId"`
	RouteResponseKey         string               `json:"routeResponseKey"`
	ModelSelectionExpression string               `json:"modelSelectionExpression,omitempty"`
	ResponseModels           map[string]string    `json:"responseModels,omitempty"`
	ResponseParameters       map[string]paramWire `json:"responseParameters,omitempty"`
}

func toRouteResponseWire(r *driver.RouteResponse) routeResponseWire {
	return routeResponseWire{
		RouteResponseID: r.RouteResponseID, RouteResponseKey: r.RouteResponseKey,
		ModelSelectionExpression: r.ModelSelectionExpression, ResponseModels: r.ResponseModels,
		ResponseParameters: paramsFromDriver(r.ResponseParameters),
	}
}

// integrationResponseRequest is the Create/UpdateIntegrationResponse body.
type integrationResponseRequest struct {
	IntegrationResponseKey      *string           `json:"integrationResponseKey"`
	ContentHandlingStrategy     *string           `json:"contentHandlingStrategy"`
	ResponseParameters          map[string]string `json:"responseParameters"`
	ResponseTemplates           map[string]string `json:"responseTemplates"`
	TemplateSelectionExpression *string           `json:"templateSelectionExpression"`
}

// integrationResponseWire is the IntegrationResponse wire object.
type integrationResponseWire struct {
	IntegrationResponseID       string            `json:"integrationResponseId"`
	IntegrationResponseKey      string            `json:"integrationResponseKey"`
	ContentHandlingStrategy     string            `json:"contentHandlingStrategy,omitempty"`
	ResponseParameters          map[string]string `json:"responseParameters,omitempty"`
	ResponseTemplates           map[string]string `json:"responseTemplates,omitempty"`
	TemplateSelectionExpression string            `json:"templateSelectionExpression,omitempty"`
}

func toIntegrationResponseWire(r *driver.IntegrationResponse) integrationResponseWire {
	return integrationResponseWire{
		IntegrationResponseID: r.IntegrationResponseID, IntegrationResponseKey: r.IntegrationResponseKey,
		ContentHandlingStrategy: r.ContentHandlingStrategy, ResponseParameters: r.ResponseParameters,
		ResponseTemplates: r.ResponseTemplates, TemplateSelectionExpression: r.TemplateSelectionExpression,
	}
}

// modelRequest is the CreateModel / UpdateModel request body.
type modelRequest struct {
	Name        *string `json:"name"`
	ContentType *string `json:"contentType"`
	Description *string `json:"description"`
	Schema      *string `json:"schema"`
}

// modelWire is the Model wire object.
type modelWire struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	ContentType string `json:"contentType,omitempty"`
	Description string `json:"description,omitempty"`
	Schema      string `json:"schema,omitempty"`
}

func toModelWire(m *driver.Model) modelWire {
	return modelWire{ModelID: m.ModelID, Name: m.Name, ContentType: m.ContentType, Description: m.Description, Schema: m.Schema}
}

// importRequest is the ImportApi / ReimportApi request body.
type importRequest struct {
	Body string `json:"body"`
}

// importResponse is the Api wire object plus the import diagnostics.
type importResponse struct {
	apiResponse
	Warnings   []string `json:"warnings,omitempty"`
	ImportInfo []string `json:"importInfo,omitempty"`
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
