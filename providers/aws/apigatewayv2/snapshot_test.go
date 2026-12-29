package apigatewayv2_test

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	src := newMock(t)
	api := createHTTPAPI(t, src)

	ig, err := src.CreateIntegration(ctx(), api.APIID, &driver.CreateIntegrationInput{
		IntegrationType: driver.IntegrationAWSProxy, IntegrationURI: "arn:aws:lambda:x",
	})
	if err != nil {
		t.Fatalf("CreateIntegration: %v", err)
	}

	rt, err := src.CreateRoute(ctx(), api.APIID, &driver.CreateRouteInput{
		RouteKey: "GET /items", Target: "integrations/" + ig.IntegrationID,
	})
	if err != nil {
		t.Fatalf("CreateRoute: %v", err)
	}

	if _, err := src.CreateStage(ctx(), api.APIID, &driver.CreateStageInput{StageName: "$default", AutoDeploy: true}); err != nil {
		t.Fatalf("CreateStage: %v", err)
	}

	data, err := snapshottest.Take(ctx(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newMock(t)
	if err := dst.Restore(ctx(), data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	gotAPI, err := dst.GetAPI(ctx(), api.APIID)
	if err != nil || gotAPI.APIEndpoint != api.APIEndpoint {
		t.Fatalf("restored GetAPI: %v, %+v", err, gotAPI)
	}

	gotRt, err := dst.GetRoute(ctx(), api.APIID, rt.RouteID)
	if err != nil || gotRt.RouteKey != "GET /items" || gotRt.Target != "integrations/"+ig.IntegrationID {
		t.Fatalf("restored GetRoute: %v, %+v", err, gotRt)
	}

	gotIg, err := dst.GetIntegration(ctx(), api.APIID, ig.IntegrationID)
	if err != nil || gotIg.IntegrationType != driver.IntegrationAWSProxy {
		t.Fatalf("restored GetIntegration: %v, %+v", err, gotIg)
	}

	gotSt, err := dst.GetStage(ctx(), api.APIID, "$default")
	if err != nil || !gotSt.AutoDeploy {
		t.Fatalf("restored GetStage: %v, %+v", err, gotSt)
	}
}

func TestSnapshotRestoreKeepsAuthorizers(t *testing.T) {
	src := newMock(t)
	api := createHTTPAPI(t, src)

	az, err := src.CreateAuthorizer(ctx(), api.APIID, &driver.CreateAuthorizerInput{
		Name: "j", AuthorizerType: driver.AuthorizerJWT,
		IdentitySource:   []string{"$request.header.Authorization"},
		JWTConfiguration: &driver.JWTConfiguration{Issuer: "https://issuer.example.com", Audience: []string{"a"}},
	})
	if err != nil {
		t.Fatalf("CreateAuthorizer: %v", err)
	}

	data, err := snapshottest.Take(ctx(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newMock(t)
	if err := dst.Restore(ctx(), data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := dst.GetAuthorizer(ctx(), api.APIID, az.AuthorizerID)
	if err != nil || got.JWTConfiguration == nil || got.JWTConfiguration.Audience[0] != "a" {
		t.Fatalf("restored GetAuthorizer: %v, %+v", err, got)
	}
}

func TestSnapshotRestoreKeepsDeploymentsAndTags(t *testing.T) {
	src := newMock(t)

	api, err := src.CreateAPI(ctx(), &driver.CreateAPIInput{
		Name: "q", ProtocolType: driver.ProtocolHTTP, Target: "https://example.com",
	})
	if err != nil {
		t.Fatalf("CreateAPI: %v", err)
	}

	stageARN := "arn:aws:apigateway:us-east-1::/apis/" + api.APIID + "/stages/$default"
	if err := src.TagResource(ctx(), stageARN, map[string]string{"k": "v"}); err != nil {
		t.Fatalf("TagResource: %v", err)
	}

	st, _ := src.GetStage(ctx(), api.APIID, "$default")

	data, err := snapshottest.Take(ctx(), src, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := newMock(t)
	if err := dst.Restore(ctx(), data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	d, err := dst.GetDeployment(ctx(), api.APIID, st.DeploymentID)
	if err != nil || !d.AutoDeployed {
		t.Fatalf("restored deployment: %v, %+v", err, d)
	}

	if err := dst.DeleteDeployment(ctx(), api.APIID, st.DeploymentID); err == nil {
		t.Fatalf("restored active deployment was deletable")
	}

	tags, err := dst.GetTags(ctx(), stageARN)
	if err != nil || tags["k"] != "v" {
		t.Fatalf("restored stage tags: %v, %v", err, tags)
	}

	gotSt, _ := dst.GetStage(ctx(), api.APIID, "$default")
	if !gotSt.APIGatewayManaged {
		t.Fatalf("restored stage lost apiGatewayManaged: %+v", gotSt)
	}
}

func TestSnapshotRestoreAccountAndWebSocketState(t *testing.T) {
	src := newMock(t)
	api, ig, rt := wsAPI(t, src)
	http := createHTTPAPI(t, src)

	if _, err := src.CreateStage(ctx(), http.APIID, &driver.CreateStageInput{
		StageName: "prod", AccessLogSettings: &driver.AccessLogSettings{DestinationARN: logGroupARN, Format: "$context.requestId"},
	}); err != nil {
		t.Fatal(err)
	}

	link := newVpcLink(t, src)
	dom := newDomain(t, src, "api.example.com")

	mp, err := src.CreateAPIMapping(ctx(), dom.DomainName, &driver.CreateAPIMappingInput{APIID: http.APIID, Stage: "prod", APIMappingKey: "v1"})
	if err != nil {
		t.Fatal(err)
	}

	md, _ := src.CreateModel(ctx(), api.APIID, &driver.CreateModelInput{Name: "Pet", Schema: petSchema})
	rr, _ := src.CreateRouteResponse(ctx(), api.APIID, rt.RouteID, &driver.CreateRouteResponseInput{RouteResponseKey: "$default"})
	ir, _ := src.CreateIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, &driver.CreateIntegrationResponseInput{IntegrationResponseKey: "$default"})

	data, err := snapshottest.Take(ctx(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := newMock(t)
	if err := dst.Restore(ctx(), data); err != nil {
		t.Fatal(err)
	}

	if got, err := dst.GetVpcLink(ctx(), link.VpcLinkID); err != nil || got.Name != "vl" || got.Tags["a"] != "b" {
		t.Fatalf("vpc link: %v %+v", err, got)
	}

	if got, err := dst.GetDomainName(ctx(), dom.DomainName); err != nil || got.Configurations[0].APIGatewayDomainName != dom.Configurations[0].APIGatewayDomainName {
		t.Fatalf("domain: %v %+v", err, got)
	}

	if got, err := dst.GetAPIMapping(ctx(), dom.DomainName, mp.APIMappingID); err != nil || got.APIMappingKey != "v1" {
		t.Fatalf("mapping: %v %+v", err, got)
	}

	if _, err := dst.GetModel(ctx(), api.APIID, md.ModelID); err != nil {
		t.Fatalf("model: %v", err)
	}

	if _, err := dst.GetRouteResponse(ctx(), api.APIID, rt.RouteID, rr.RouteResponseID); err != nil {
		t.Fatalf("route response: %v", err)
	}

	if _, err := dst.GetIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, ir.IntegrationResponseID); err != nil {
		t.Fatalf("integration response: %v", err)
	}

	st, _ := dst.GetStage(ctx(), http.APIID, "prod")
	if st.AccessLogSettings == nil || st.AccessLogSettings.DestinationARN != logGroupARN {
		t.Fatalf("access log settings lost: %+v", st)
	}

	if id, stage, _, ok := dst.ResolveDomain("api.example.com", "/v1/x"); !ok || id != http.APIID || stage != "prod" {
		t.Fatalf("restored domain does not resolve: %v %v %v", id, stage, ok)
	}
}
