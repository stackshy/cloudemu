package apigatewayv2_test

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/apigatewayv2"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

// wsAPI is a WebSocket API with a mock integration and a $default route.
func wsAPI(t *testing.T, m *apigatewayv2.Mock) (api *driver.API, ig *driver.Integration, rt *driver.Route) {
	t.Helper()

	api, err := m.CreateAPI(ctx(), &driver.CreateAPIInput{
		Name: "ws", ProtocolType: driver.ProtocolWebSocket, RouteSelectionExpression: "$request.body.action",
	})
	if err != nil {
		t.Fatal(err)
	}

	ig, err = m.CreateIntegration(ctx(), api.APIID, &driver.CreateIntegrationInput{IntegrationType: driver.IntegrationMock})
	if err != nil {
		t.Fatal(err)
	}

	rt, err = m.CreateRoute(ctx(), api.APIID, &driver.CreateRouteInput{
		RouteKey: "$default", Target: "integrations/" + ig.IntegrationID,
		RouteResponseSelectionExpression: "$default", ModelSelectionExpression: "$default",
		RequestModels:     map[string]string{"application/json": "Pet"},
		RequestParameters: map[string]driver.ParamConstraint{"route.request.header.Auth": {Required: true}},
	})
	if err != nil {
		t.Fatal(err)
	}

	return api, ig, rt
}

func TestRouteFieldsForWebSocket(t *testing.T) {
	m := newMock(t)
	api, _, rt := wsAPI(t, m)

	got, _ := m.GetRoute(ctx(), api.APIID, rt.RouteID)
	if got.RouteResponseSelectionExpression != "$default" || got.RequestModels["application/json"] != "Pet" ||
		!got.RequestParameters["route.request.header.Auth"].Required {
		t.Fatalf("route = %+v", got)
	}

	sel := "$request.body.x"

	up, err := m.UpdateRoute(ctx(), api.APIID, rt.RouteID, &driver.UpdateRouteInput{
		ModelSelectionExpression: &sel, RequestModels: map[string]string{"text/plain": "Other"},
	})
	if err != nil || up.ModelSelectionExpression != sel || len(up.RequestModels) != 1 || up.RequestModels["text/plain"] != "Other" {
		t.Fatalf("UpdateRoute: %v %+v", err, up)
	}
}

func TestRouteResponses(t *testing.T) {
	m := newMock(t)
	api, _, rt := wsAPI(t, m)

	rr, err := m.CreateRouteResponse(ctx(), api.APIID, rt.RouteID, &driver.CreateRouteResponseInput{
		RouteResponseKey: "$default", ResponseModels: map[string]string{"application/json": "Pet"},
		ResponseParameters: map[string]driver.ParamConstraint{"method.response.header.X": {Required: true}},
	})
	if err != nil || len(rr.RouteResponseID) != 10 {
		t.Fatalf("CreateRouteResponse: %v %+v", err, rr)
	}

	if _, err := m.CreateRouteResponse(ctx(), api.APIID, rt.RouteID, &driver.CreateRouteResponseInput{RouteResponseKey: "$default"}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("duplicate key = %v", err)
	}

	if _, err := m.CreateRouteResponse(ctx(), api.APIID, rt.RouteID, &driver.CreateRouteResponseInput{}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("empty key = %v", err)
	}

	if _, err := m.CreateRouteResponse(ctx(), api.APIID, "nope", &driver.CreateRouteResponseInput{RouteResponseKey: "a"}); !cerrors.IsNotFound(err) {
		t.Fatalf("unknown route = %v", err)
	}

	other, err := m.CreateRouteResponse(ctx(), api.APIID, rt.RouteID, &driver.CreateRouteResponseInput{RouteResponseKey: "/200/"})
	if err != nil {
		t.Fatal(err)
	}

	key := "$default"
	if _, err := m.UpdateRouteResponse(ctx(), api.APIID, rt.RouteID, other.RouteResponseID, &driver.UpdateRouteResponseInput{RouteResponseKey: &key}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("update to taken key = %v", err)
	}

	newKey := "/201/"

	up, err := m.UpdateRouteResponse(ctx(), api.APIID, rt.RouteID, other.RouteResponseID, &driver.UpdateRouteResponseInput{RouteResponseKey: &newKey})
	if err != nil || up.RouteResponseKey != newKey {
		t.Fatalf("update = %v %+v", err, up)
	}

	list, _, err := m.GetRouteResponses(ctx(), api.APIID, rt.RouteID, &driver.PageInput{MaxResults: "1"})
	if err != nil || len(list) != 1 {
		t.Fatalf("paged list = %v %v", list, err)
	}

	if err := m.DeleteRouteResponse(ctx(), api.APIID, rt.RouteID, rr.RouteResponseID); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetRouteResponse(ctx(), api.APIID, rt.RouteID, rr.RouteResponseID); !cerrors.IsNotFound(err) {
		t.Fatalf("after delete = %v", err)
	}

	// Deleting the route removes its responses.
	if err := m.DeleteRoute(ctx(), api.APIID, rt.RouteID); err != nil {
		t.Fatal(err)
	}

	if _, _, err := m.GetRouteResponses(ctx(), api.APIID, rt.RouteID, nil); !cerrors.IsNotFound(err) {
		t.Fatalf("responses of deleted route = %v", err)
	}
}

func TestResponsesRejectedOnHTTPAPI(t *testing.T) {
	m := newMock(t)
	api := createHTTPAPI(t, m)

	ig, err := m.CreateIntegration(ctx(), api.APIID, &driver.CreateIntegrationInput{IntegrationType: driver.IntegrationAWSProxy, IntegrationURI: lambdaARN})
	if err != nil {
		t.Fatal(err)
	}

	rt, err := m.CreateRoute(ctx(), api.APIID, &driver.CreateRouteInput{RouteKey: "GET /a", Target: "integrations/" + ig.IntegrationID})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateRouteResponse(ctx(), api.APIID, rt.RouteID, &driver.CreateRouteResponseInput{RouteResponseKey: "$default"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("route response on HTTP API = %v", err)
	}

	if _, err := m.CreateIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, &driver.CreateIntegrationResponseInput{IntegrationResponseKey: "$default"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("integration response on HTTP API = %v", err)
	}

	if _, err := m.CreateModel(ctx(), api.APIID, &driver.CreateModelInput{Name: "M", Schema: "{}"}); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("model on HTTP API = %v", err)
	}
}

func TestIntegrationResponses(t *testing.T) {
	m := newMock(t)
	api, ig, _ := wsAPI(t, m)

	ir, err := m.CreateIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, &driver.CreateIntegrationResponseInput{
		IntegrationResponseKey: "$default", ContentHandlingStrategy: "CONVERT_TO_TEXT",
		ResponseParameters:          map[string]string{"method.response.header.X": "'v'", "method.response.header.Y": "integration.response.body.id"},
		ResponseTemplates:           map[string]string{"application/json": "{}"},
		TemplateSelectionExpression: "$default",
	})
	if err != nil {
		t.Fatalf("CreateIntegrationResponse: %v", err)
	}

	bad := map[string]driver.CreateIntegrationResponseInput{
		"duplicate key":  {IntegrationResponseKey: "$default"},
		"empty key":      {},
		"bad strategy":   {IntegrationResponseKey: "k", ContentHandlingStrategy: "NOPE"},
		"bad param key":  {IntegrationResponseKey: "k", ResponseParameters: map[string]string{"foo": "'v'"}},
		"bad param expr": {IntegrationResponseKey: "k", ResponseParameters: map[string]string{"method.response.header.X": "$context.x"}},
	}

	for name, in := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, &in)
			if !cerrors.IsInvalidArgument(err) && !cerrors.IsAlreadyExists(err) {
				t.Fatalf("err = %v", err)
			}
		})
	}

	if _, err := m.CreateIntegrationResponse(ctx(), api.APIID, "nope", &driver.CreateIntegrationResponseInput{IntegrationResponseKey: "k"}); !cerrors.IsNotFound(err) {
		t.Fatalf("unknown integration = %v", err)
	}

	desc := "CONVERT_TO_BINARY"

	up, err := m.UpdateIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, ir.IntegrationResponseID,
		&driver.UpdateIntegrationResponseInput{ContentHandlingStrategy: &desc})
	if err != nil || up.ContentHandlingStrategy != desc || up.ResponseTemplates["application/json"] != "{}" {
		t.Fatalf("update = %v %+v", err, up)
	}

	list, _, err := m.GetIntegrationResponses(ctx(), api.APIID, ig.IntegrationID, nil)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v %v", list, err)
	}

	if err := m.DeleteIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, ir.IntegrationResponseID); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetIntegrationResponse(ctx(), api.APIID, ig.IntegrationID, ir.IntegrationResponseID); !cerrors.IsNotFound(err) {
		t.Fatalf("after delete = %v", err)
	}
}

const petSchema = `{"type":"object","required":["name"],"properties":{"name":{"type":"string"},"age":{"type":"integer"},` +
	`"tags":{"type":"array","items":{"type":"string"}},"owner":{"type":"object","properties":{"id":{"type":"number"}}}}}`

func TestModels(t *testing.T) {
	m := newMock(t)
	api, _, _ := wsAPI(t, m)

	md, err := m.CreateModel(ctx(), api.APIID, &driver.CreateModelInput{Name: "Pet", Schema: petSchema, Description: "d"})
	if err != nil || md.ContentType != "application/json" || len(md.ModelID) != 10 {
		t.Fatalf("CreateModel: %v %+v", err, md)
	}

	bad := map[string]driver.CreateModelInput{
		"duplicate":        {Name: "Pet", Schema: "{}"},
		"non alphanumeric": {Name: "my-model", Schema: "{}"},
		"empty name":       {Schema: "{}"},
		"no schema":        {Name: "X"},
		"not json":         {Name: "X", Schema: "nope"},
		"not object":       {Name: "X", Schema: "[]"},
		"unknown type":     {Name: "X", Schema: `{"type":"wat"}`},
		"bad required":     {Name: "X", Schema: `{"required":"name"}`},
		"bad property":     {Name: "X", Schema: `{"properties":{"a":1}}`},
		"bad items":        {Name: "X", Schema: `{"type":"array","items":3}`},
		"bad type list":    {Name: "X", Schema: `{"type":[1]}`},
	}

	for name, in := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := m.CreateModel(ctx(), api.APIID, &in)
			if !cerrors.IsInvalidArgument(err) && !cerrors.IsAlreadyExists(err) {
				t.Fatalf("err = %v", err)
			}
		})
	}

	if _, err := m.CreateModel(ctx(), api.APIID, &driver.CreateModelInput{Name: "Text", ContentType: "text/plain", Schema: "not json is fine"}); err != nil {
		t.Fatalf("non-JSON model: %v", err)
	}

	name := "Cat"

	up, err := m.UpdateModel(ctx(), api.APIID, md.ModelID, &driver.UpdateModelInput{Name: &name})
	if err != nil || up.Name != name || up.Schema != petSchema {
		t.Fatalf("UpdateModel: %v %+v", err, up)
	}

	taken := "Text"
	if _, err := m.UpdateModel(ctx(), api.APIID, md.ModelID, &driver.UpdateModelInput{Name: &taken}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("rename to taken = %v", err)
	}

	list, _, _ := m.GetModels(ctx(), api.APIID, nil)
	if len(list) != 2 {
		t.Fatalf("models = %v", list)
	}

	if err := m.DeleteModel(ctx(), api.APIID, md.ModelID); err != nil {
		t.Fatal(err)
	}

	if _, err := m.GetModel(ctx(), api.APIID, md.ModelID); !cerrors.IsNotFound(err) {
		t.Fatalf("after delete = %v", err)
	}

	if _, err := m.GetModelTemplate(ctx(), api.APIID, md.ModelID); !cerrors.IsNotFound(err) {
		t.Fatalf("template of deleted = %v", err)
	}
}

func TestModelTemplate(t *testing.T) {
	m := newMock(t)
	api, _, _ := wsAPI(t, m)

	md, _ := m.CreateModel(ctx(), api.APIID, &driver.CreateModelInput{Name: "Pet", Schema: petSchema})

	tpl, err := m.GetModelTemplate(ctx(), api.APIID, md.ModelID)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"#set($inputRoot = $input.path('$'))", `"name" : "$inputRoot.name"`, `"age" : $inputRoot.age`,
		"#foreach($elem in $inputRoot.tags)", `"id" : $inputRoot.owner.id`,
	} {
		if !strings.Contains(tpl, want) {
			t.Errorf("template missing %q:\n%s", want, tpl)
		}
	}
}
