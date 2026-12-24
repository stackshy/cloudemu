package apigatewayv2_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
)

const (
	extSubnet = "subnet-0123456789abcdef0"
	extSG     = "sg-0123456789abcdef0"
	extCert   = "arn:aws:acm:us-east-1:000000000000:certificate/11111111-2222-3333-4444-555555555555"
	extLogARN = "arn:aws:logs:us-east-1:000000000000:log-group:/apigw/x"
)

// wantAPIErr asserts err is the smithy error type T.
func wantAPIErr[T error](t *testing.T, err error) {
	t.Helper()

	var target T
	if !errors.As(err, &target) {
		t.Fatalf("error = %v (%T), want %T", err, err, target)
	}
}

func TestSDKVpcLinks(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)

	l, err := c.CreateVpcLink(ctx, &apigatewayv2.CreateVpcLinkInput{
		Name: aws.String("vl"), SubnetIds: []string{extSubnet}, SecurityGroupIds: []string{extSG}, Tags: map[string]string{"a": "b"},
	})
	if err != nil {
		t.Fatalf("CreateVpcLink: %v", err)
	}

	if l.VpcLinkStatus != types.VpcLinkStatusAvailable || l.VpcLinkVersion != types.VpcLinkVersionV2 ||
		l.Tags["a"] != "b" || l.SubnetIds[0] != extSubnet || l.CreatedDate == nil {
		t.Fatalf("link = %+v", l)
	}

	got, err := c.GetVpcLink(ctx, &apigatewayv2.GetVpcLinkInput{VpcLinkId: l.VpcLinkId})
	if err != nil || aws.ToString(got.Name) != "vl" {
		t.Fatalf("GetVpcLink: %v %+v", err, got)
	}

	up, err := c.UpdateVpcLink(ctx, &apigatewayv2.UpdateVpcLinkInput{VpcLinkId: l.VpcLinkId, Name: aws.String("renamed")})
	if err != nil || aws.ToString(up.Name) != "renamed" {
		t.Fatalf("UpdateVpcLink: %v %+v", err, up)
	}

	list, err := c.GetVpcLinks(ctx, &apigatewayv2.GetVpcLinksInput{})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("GetVpcLinks: %v %+v", err, list)
	}

	if _, err := c.CreateVpcLink(ctx, &apigatewayv2.CreateVpcLinkInput{Name: aws.String("x"), SubnetIds: []string{"bad"}}); err != nil {
		wantAPIErr[*types.BadRequestException](t, err)
	} else {
		t.Fatal("bad subnet accepted")
	}

	if _, err := c.CreateVpcLink(ctx, &apigatewayv2.CreateVpcLinkInput{Name: aws.String("x")}); err == nil {
		t.Fatal("missing subnets accepted")
	}

	if _, err := c.DeleteVpcLink(ctx, &apigatewayv2.DeleteVpcLinkInput{VpcLinkId: l.VpcLinkId}); err != nil {
		t.Fatalf("DeleteVpcLink: %v", err)
	}

	_, err = c.GetVpcLink(ctx, &apigatewayv2.GetVpcLinkInput{VpcLinkId: l.VpcLinkId})
	wantAPIErr[*types.NotFoundException](t, err)

	_, err = c.DeleteVpcLink(ctx, &apigatewayv2.DeleteVpcLinkInput{VpcLinkId: l.VpcLinkId})
	wantAPIErr[*types.NotFoundException](t, err)
}

func TestSDKPrivateIntegration(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	l, _ := c.CreateVpcLink(ctx, &apigatewayv2.CreateVpcLinkInput{Name: aws.String("vl"), SubnetIds: []string{extSubnet}})

	ig, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: types.IntegrationTypeHttpProxy, IntegrationUri: aws.String("arn:aws:elasticloadbalancing:x"),
		IntegrationMethod: aws.String("ANY"), ConnectionType: types.ConnectionTypeVpcLink, ConnectionId: l.VpcLinkId,
		PayloadFormatVersion: aws.String("1.0"), TlsConfig: &types.TlsConfigInput{ServerNameToVerify: aws.String("example.com")},
	})
	if err != nil {
		t.Fatalf("CreateIntegration: %v", err)
	}

	if ig.ConnectionType != types.ConnectionTypeVpcLink || aws.ToString(ig.ConnectionId) != aws.ToString(l.VpcLinkId) ||
		aws.ToString(ig.TlsConfig.ServerNameToVerify) != "example.com" {
		t.Fatalf("integration = %+v", ig)
	}

	_, err = c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: types.IntegrationTypeHttpProxy, IntegrationUri: aws.String("https://x"),
		IntegrationMethod: aws.String("ANY"), ConnectionType: types.ConnectionTypeVpcLink, ConnectionId: aws.String("missing"),
		PayloadFormatVersion: aws.String("1.0"),
	})
	wantAPIErr[*types.BadRequestException](t, err)
}

func TestSDKDomainNamesAndMappings(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	if _, err := c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("prod")}); err != nil {
		t.Fatal(err)
	}

	d, err := c.CreateDomainName(ctx, &apigatewayv2.CreateDomainNameInput{
		DomainName: aws.String("api.example.com"), Tags: map[string]string{"k": "v"},
		DomainNameConfigurations: []types.DomainNameConfiguration{{
			CertificateArn: aws.String(extCert), EndpointType: types.EndpointTypeRegional, SecurityPolicy: types.SecurityPolicyTls12,
		}},
		MutualTlsAuthentication: &types.MutualTlsAuthenticationInput{TruststoreUri: aws.String("s3://bucket/trust.pem")},
	})
	if err != nil {
		t.Fatalf("CreateDomainName: %v", err)
	}

	cfg := d.DomainNameConfigurations[0]
	if aws.ToString(d.ApiMappingSelectionExpression) != "$request.basepath" || cfg.DomainNameStatus != types.DomainNameStatusAvailable ||
		!strings.HasSuffix(aws.ToString(cfg.ApiGatewayDomainName), ".execute-api.us-east-1.amazonaws.com") ||
		aws.ToString(cfg.HostedZoneId) == "" || d.Tags["k"] != "v" ||
		aws.ToString(d.MutualTlsAuthentication.TruststoreUri) != "s3://bucket/trust.pem" || cfg.CertificateUploadDate == nil {
		t.Fatalf("domain = %+v", d)
	}

	_, err = c.CreateDomainName(ctx, &apigatewayv2.CreateDomainNameInput{
		DomainName:               aws.String("api.example.com"),
		DomainNameConfigurations: []types.DomainNameConfiguration{{CertificateArn: aws.String(extCert)}},
	})
	wantAPIErr[*types.ConflictException](t, err)

	_, err = c.CreateDomainName(ctx, &apigatewayv2.CreateDomainNameInput{DomainName: aws.String("Bad_Name")})
	wantAPIErr[*types.BadRequestException](t, err)

	up, err := c.UpdateDomainName(ctx, &apigatewayv2.UpdateDomainNameInput{
		DomainName:               aws.String("api.example.com"),
		DomainNameConfigurations: []types.DomainNameConfiguration{{CertificateArn: aws.String(extCert), SecurityPolicy: types.SecurityPolicyTls12}},
	})
	if err != nil || up.DomainNameConfigurations[0].ApiGatewayDomainName == nil {
		t.Fatalf("UpdateDomainName: %v %+v", err, up)
	}

	list, err := c.GetDomainNames(ctx, &apigatewayv2.GetDomainNamesInput{})
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("GetDomainNames: %v", err)
	}

	mp, err := c.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String("api.example.com"), ApiId: aws.String(apiID), Stage: aws.String("prod"), ApiMappingKey: aws.String("v1"),
	})
	if err != nil || aws.ToString(mp.ApiMappingKey) != "v1" {
		t.Fatalf("CreateApiMapping: %v %+v", err, mp)
	}

	_, err = c.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String("api.example.com"), ApiId: aws.String(apiID), Stage: aws.String("prod"), ApiMappingKey: aws.String("v1"),
	})
	wantAPIErr[*types.ConflictException](t, err)

	_, err = c.CreateApiMapping(ctx, &apigatewayv2.CreateApiMappingInput{
		DomainName: aws.String("api.example.com"), ApiId: aws.String(apiID), Stage: aws.String("nope"),
	})
	wantAPIErr[*types.NotFoundException](t, err)

	upm, err := c.UpdateApiMapping(ctx, &apigatewayv2.UpdateApiMappingInput{
		DomainName: aws.String("api.example.com"), ApiMappingId: mp.ApiMappingId, ApiId: aws.String(apiID), ApiMappingKey: aws.String("v2"),
	})
	if err != nil || aws.ToString(upm.ApiMappingKey) != "v2" || aws.ToString(upm.Stage) != "prod" {
		t.Fatalf("UpdateApiMapping: %v %+v", err, upm)
	}

	maps, err := c.GetApiMappings(ctx, &apigatewayv2.GetApiMappingsInput{DomainName: aws.String("api.example.com")})
	if err != nil || len(maps.Items) != 1 {
		t.Fatalf("GetApiMappings: %v", err)
	}

	if _, err := c.DeleteApiMapping(ctx, &apigatewayv2.DeleteApiMappingInput{DomainName: aws.String("api.example.com"), ApiMappingId: mp.ApiMappingId}); err != nil {
		t.Fatal(err)
	}

	_, err = c.GetApiMapping(ctx, &apigatewayv2.GetApiMappingInput{DomainName: aws.String("api.example.com"), ApiMappingId: mp.ApiMappingId})
	wantAPIErr[*types.NotFoundException](t, err)

	if _, err := c.DeleteDomainName(ctx, &apigatewayv2.DeleteDomainNameInput{DomainName: aws.String("api.example.com")}); err != nil {
		t.Fatal(err)
	}

	_, err = c.GetDomainName(ctx, &apigatewayv2.GetDomainNameInput{DomainName: aws.String("api.example.com")})
	wantAPIErr[*types.NotFoundException](t, err)
}

func TestSDKStageAccessLogSettings(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeHttp)

	_, err := c.CreateStage(ctx, &apigatewayv2.CreateStageInput{
		ApiId: aws.String(apiID), StageName: aws.String("p"),
		AccessLogSettings: &types.AccessLogSettings{DestinationArn: aws.String(extLogARN), Format: aws.String("$context.requestId")},
	})
	wantAPIErr[*types.BadRequestException](t, err) // the log group does not exist

	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{
		ApiId: aws.String(apiID), StageName: aws.String("p"),
		AccessLogSettings: &types.AccessLogSettings{DestinationArn: aws.String("bad"), Format: aws.String("$context.requestId")},
	})
	wantAPIErr[*types.BadRequestException](t, err)
}

func TestSDKWebSocketModelsAndResponses(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)
	apiID := sdkAPI(t, c, types.ProtocolTypeWebsocket)

	md, err := c.CreateModel(ctx, &apigatewayv2.CreateModelInput{
		ApiId: aws.String(apiID), Name: aws.String("Pet"), Schema: aws.String(`{"type":"object","properties":{"name":{"type":"string"}}}`),
	})
	if err != nil || aws.ToString(md.ContentType) != "application/json" {
		t.Fatalf("CreateModel: %v %+v", err, md)
	}

	_, err = c.CreateModel(ctx, &apigatewayv2.CreateModelInput{ApiId: aws.String(apiID), Name: aws.String("Pet"), Schema: aws.String("{}")})
	wantAPIErr[*types.ConflictException](t, err)

	_, err = c.CreateModel(ctx, &apigatewayv2.CreateModelInput{ApiId: aws.String(apiID), Name: aws.String("Bad"), Schema: aws.String("{")})
	wantAPIErr[*types.BadRequestException](t, err)

	tpl, err := c.GetModelTemplate(ctx, &apigatewayv2.GetModelTemplateInput{ApiId: aws.String(apiID), ModelId: md.ModelId})
	if err != nil || !strings.Contains(aws.ToString(tpl.Value), `"name" : "$inputRoot.name"`) {
		t.Fatalf("GetModelTemplate: %v %+v", err, tpl)
	}

	um, err := c.UpdateModel(ctx, &apigatewayv2.UpdateModelInput{ApiId: aws.String(apiID), ModelId: md.ModelId, Description: aws.String("d")})
	if err != nil || aws.ToString(um.Description) != "d" {
		t.Fatalf("UpdateModel: %v", err)
	}

	models, err := c.GetModels(ctx, &apigatewayv2.GetModelsInput{ApiId: aws.String(apiID)})
	if err != nil || len(models.Items) != 1 {
		t.Fatalf("GetModels: %v", err)
	}

	ig, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{ApiId: aws.String(apiID), IntegrationType: types.IntegrationTypeMock})
	if err != nil {
		t.Fatal(err)
	}

	rt, err := c.CreateRoute(ctx, &apigatewayv2.CreateRouteInput{
		ApiId: aws.String(apiID), RouteKey: aws.String("$default"), Target: aws.String("integrations/" + aws.ToString(ig.IntegrationId)),
		RouteResponseSelectionExpression: aws.String("$default"), ModelSelectionExpression: aws.String("$default"),
		RequestModels:     map[string]string{"application/json": "Pet"},
		RequestParameters: map[string]types.ParameterConstraints{"route.request.header.Auth": {Required: aws.Bool(true)}},
	})
	if err != nil || aws.ToString(rt.RouteResponseSelectionExpression) != "$default" || rt.RequestModels["application/json"] != "Pet" ||
		!aws.ToBool(rt.RequestParameters["route.request.header.Auth"].Required) {
		t.Fatalf("CreateRoute: %v %+v", err, rt)
	}

	rr, err := c.CreateRouteResponse(ctx, &apigatewayv2.CreateRouteResponseInput{
		ApiId: aws.String(apiID), RouteId: rt.RouteId, RouteResponseKey: aws.String("$default"),
		ResponseModels:     map[string]string{"application/json": "Pet"},
		ResponseParameters: map[string]types.ParameterConstraints{"method.response.header.X": {Required: aws.Bool(true)}},
	})
	if err != nil || !aws.ToBool(rr.ResponseParameters["method.response.header.X"].Required) {
		t.Fatalf("CreateRouteResponse: %v %+v", err, rr)
	}

	_, err = c.CreateRouteResponse(ctx, &apigatewayv2.CreateRouteResponseInput{ApiId: aws.String(apiID), RouteId: rt.RouteId, RouteResponseKey: aws.String("$default")})
	wantAPIErr[*types.ConflictException](t, err)

	urr, err := c.UpdateRouteResponse(ctx, &apigatewayv2.UpdateRouteResponseInput{
		ApiId: aws.String(apiID), RouteId: rt.RouteId, RouteResponseId: rr.RouteResponseId, ModelSelectionExpression: aws.String("$x"),
	})
	if err != nil || aws.ToString(urr.ModelSelectionExpression) != "$x" || aws.ToString(urr.RouteResponseKey) != "$default" {
		t.Fatalf("UpdateRouteResponse: %v %+v", err, urr)
	}

	lrr, err := c.GetRouteResponses(ctx, &apigatewayv2.GetRouteResponsesInput{ApiId: aws.String(apiID), RouteId: rt.RouteId})
	if err != nil || len(lrr.Items) != 1 {
		t.Fatalf("GetRouteResponses: %v", err)
	}

	ir, err := c.CreateIntegrationResponse(ctx, &apigatewayv2.CreateIntegrationResponseInput{
		ApiId: aws.String(apiID), IntegrationId: ig.IntegrationId, IntegrationResponseKey: aws.String("$default"),
		ContentHandlingStrategy: types.ContentHandlingStrategyConvertToText, TemplateSelectionExpression: aws.String("$default"),
		ResponseTemplates:  map[string]string{"application/json": "{}"},
		ResponseParameters: map[string]string{"method.response.header.X": "'v'"},
	})
	if err != nil || ir.ContentHandlingStrategy != types.ContentHandlingStrategyConvertToText || ir.ResponseTemplates["application/json"] != "{}" {
		t.Fatalf("CreateIntegrationResponse: %v %+v", err, ir)
	}

	_, err = c.CreateIntegrationResponse(ctx, &apigatewayv2.CreateIntegrationResponseInput{
		ApiId: aws.String(apiID), IntegrationId: ig.IntegrationId, IntegrationResponseKey: aws.String("k"),
		ResponseParameters: map[string]string{"bad": "'v'"},
	})
	wantAPIErr[*types.BadRequestException](t, err)

	if _, err := c.DeleteIntegrationResponse(ctx, &apigatewayv2.DeleteIntegrationResponseInput{
		ApiId: aws.String(apiID), IntegrationId: ig.IntegrationId, IntegrationResponseId: ir.IntegrationResponseId,
	}); err != nil {
		t.Fatal(err)
	}

	_, err = c.GetIntegrationResponse(ctx, &apigatewayv2.GetIntegrationResponseInput{
		ApiId: aws.String(apiID), IntegrationId: ig.IntegrationId, IntegrationResponseId: ir.IntegrationResponseId,
	})
	wantAPIErr[*types.NotFoundException](t, err)

	if _, err := c.DeleteRouteResponse(ctx, &apigatewayv2.DeleteRouteResponseInput{ApiId: aws.String(apiID), RouteId: rt.RouteId, RouteResponseId: rr.RouteResponseId}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.DeleteModel(ctx, &apigatewayv2.DeleteModelInput{ApiId: aws.String(apiID), ModelId: md.ModelId}); err != nil {
		t.Fatal(err)
	}

	_, err = c.GetModel(ctx, &apigatewayv2.GetModelInput{ApiId: aws.String(apiID), ModelId: md.ModelId})
	wantAPIErr[*types.NotFoundException](t, err)

	httpID := sdkAPI(t, c, types.ProtocolTypeHttp)
	_, err = c.CreateModel(ctx, &apigatewayv2.CreateModelInput{ApiId: aws.String(httpID), Name: aws.String("M"), Schema: aws.String("{}")})
	wantAPIErr[*types.BadRequestException](t, err)
}

const sdkOAS = `{"openapi":"3.0.1","info":{"title":"imp","version":"1.0"},
"x-amazon-apigateway-cors":{"allowOrigins":["*"],"allowMethods":["GET"]},
"paths":{"/hello":{"get":{"operationId":"hello","x-amazon-apigateway-integration":{"type":"aws_proxy","httpMethod":"POST",
"uri":"arn:aws:lambda:us-east-1:000000000000:function:f","payloadFormatVersion":"2.0"}}}}}`

func TestSDKImportReimportExport(t *testing.T) {
	ctx := context.Background()
	c := newSDK(t)

	imp, err := c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(sdkOAS)})
	if err != nil {
		t.Fatalf("ImportApi: %v", err)
	}

	if aws.ToString(imp.Name) != "imp" || imp.ProtocolType != types.ProtocolTypeHttp || imp.CorsConfiguration == nil {
		t.Fatalf("imported api = %+v", imp)
	}

	routes, _ := c.GetRoutes(ctx, &apigatewayv2.GetRoutesInput{ApiId: imp.ApiId})
	if len(routes.Items) != 1 || aws.ToString(routes.Items[0].RouteKey) != "GET /hello" || aws.ToString(routes.Items[0].OperationName) != "hello" {
		t.Fatalf("routes = %+v", routes.Items)
	}

	exp, err := c.ExportApi(ctx, &apigatewayv2.ExportApiInput{ApiId: imp.ApiId, Specification: aws.String("OAS30"), OutputType: aws.String("JSON")})
	if err != nil || !strings.Contains(string(exp.Body), `"x-amazon-apigateway-integration"`) || !strings.Contains(string(exp.Body), `"/hello"`) {
		t.Fatalf("ExportApi: %v %s", err, exp.Body)
	}

	yml, err := c.ExportApi(ctx, &apigatewayv2.ExportApiInput{
		ApiId: imp.ApiId, Specification: aws.String("OAS30"), OutputType: aws.String("YAML"), IncludeExtensions: aws.Bool(false),
	})
	if err != nil || strings.Contains(string(yml.Body), "x-amazon-apigateway-integration") || !strings.Contains(string(yml.Body), "openapi: 3.0.1") {
		t.Fatalf("YAML export: %v %s", err, yml.Body)
	}

	re, err := c.ReimportApi(ctx, &apigatewayv2.ReimportApiInput{
		ApiId: imp.ApiId,
		Body:  aws.String(`{"openapi":"3.0.1","info":{"title":"again","version":"2"},"paths":{}}`),
	})
	if err != nil || aws.ToString(re.Name) != "again" || re.CorsConfiguration != nil {
		t.Fatalf("ReimportApi: %v %+v", err, re)
	}

	if routes, _ = c.GetRoutes(ctx, &apigatewayv2.GetRoutesInput{ApiId: imp.ApiId}); len(routes.Items) != 0 {
		t.Fatalf("routes after reimport = %+v", routes.Items)
	}

	_, err = c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(`{"swagger":"2.0"}`)})
	wantAPIErr[*types.BadRequestException](t, err)

	_, err = c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(sdkOAS), Basepath: aws.String("sideways")})
	wantAPIErr[*types.BadRequestException](t, err)

	warn := `{"openapi":"3.0.1","info":{"title":"w","version":"1"},"paths":{"/x":{"get":{"x-amazon-apigateway-integration":{"type":"aws","uri":"u"}}}}}`

	_, err = c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(warn), FailOnWarnings: aws.Bool(true)})
	wantAPIErr[*types.BadRequestException](t, err)

	ok, err := c.ImportApi(ctx, &apigatewayv2.ImportApiInput{Body: aws.String(warn)})
	if err != nil || len(ok.Warnings) != 1 {
		t.Fatalf("lenient import: %v %+v", err, ok)
	}

	_, err = c.ReimportApi(ctx, &apigatewayv2.ReimportApiInput{ApiId: aws.String("nope"), Body: aws.String(sdkOAS)})
	wantAPIErr[*types.NotFoundException](t, err)

	_, err = c.ExportApi(ctx, &apigatewayv2.ExportApiInput{ApiId: imp.ApiId, Specification: aws.String("OAS31"), OutputType: aws.String("JSON")})
	wantAPIErr[*types.BadRequestException](t, err)

	_, err = c.ExportApi(ctx, &apigatewayv2.ExportApiInput{ApiId: aws.String("nope"), Specification: aws.String("OAS30"), OutputType: aws.String("JSON")})
	wantAPIErr[*types.NotFoundException](t, err)
}
