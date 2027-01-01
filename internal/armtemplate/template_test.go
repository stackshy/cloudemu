package armtemplate

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func ptrEnv() *Env {
	return &Env{Subscription: testSub, ResourceGroup: "rg1", Location: "westus2", DeploymentName: "d1", Mode: "Incremental"}
}

func mustSession(t *testing.T, doc string, provided map[string]any) *Session {
	t.Helper()

	tpl, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	s, err := tpl.NewSession(ptrEnv(), provided)
	if err != nil {
		t.Fatalf("session: %v", err)
	}

	return s
}

func TestParseRejectsMalformedTemplates(t *testing.T) {
	for name, doc := range map[string]string{
		"not json":         `{`,
		"not an object":    `[]`,
		"no schema":        `{"contentVersion":"1","resources":[]}`,
		"no contentVer":    `{"$schema":"s","resources":[]}`,
		"no resources":     `{"$schema":"s","contentVersion":"1"}`,
		"user functions":   `{"$schema":"s","contentVersion":"1","resources":[],"functions":[{"namespace":"n"}]}`,
		"param without ty": `{"$schema":"s","contentVersion":"1","resources":[],"parameters":{"p":{}}}`,
		"bad var copy":     `{"$schema":"s","contentVersion":"1","resources":[],"variables":{"copy":{}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(doc))

			var terr *Error
			if !errors.As(err, &terr) || terr.Code != CodeInvalidTemplate {
				t.Errorf("Parse = %v, want an InvalidTemplate error", err)
			}
		})
	}
}

func TestParametersAndDefaults(t *testing.T) {
	doc := `{"$schema":"s","contentVersion":"1","resources":[],"parameters":{
		"name":{"type":"string"},
		"loc":{"type":"string","defaultValue":"[resourceGroup().location]"},
		"count":{"type":"int","defaultValue":2,"minValue":1,"maxValue":5},
		"sku":{"type":"string","defaultValue":"a","allowedValues":["a","b"]},
		"secret":{"type":"securestring","defaultValue":"s3"},
		"short":{"type":"string","defaultValue":"abc","minLength":2,"maxLength":4}}}`

	s := mustSession(t, doc, map[string]any{"NAME": "n1", "count": int64(3)})
	got := s.Parameters()

	if got["name"].Value != "n1" || got["name"].Type != "String" {
		t.Errorf("name = %+v", got["name"])
	}

	if got["loc"].Value != "westus2" {
		t.Errorf("loc default = %+v, want resource group location", got["loc"])
	}

	if got["count"].Value != int64(3) || got["count"].Type != "Int" {
		t.Errorf("count = %+v", got["count"])
	}

	if !got["secret"].Secure || got["secret"].Type != "SecureString" {
		t.Errorf("secret = %+v", got["secret"])
	}
}

func TestParameterValidation(t *testing.T) {
	doc := `{"$schema":"s","contentVersion":"1","resources":[],"parameters":{
		"name":{"type":"string"},
		"count":{"type":"int","defaultValue":2,"minValue":1,"maxValue":5},
		"sku":{"type":"string","defaultValue":"a","allowedValues":["a","b"]},
		"short":{"type":"string","defaultValue":"abc","minLength":2,"maxLength":4}}}`

	tpl, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}

	for name, provided := range map[string]map[string]any{
		"missing required":  {},
		"unknown parameter": {"name": "n", "extra": "x"},
		"wrong type":        {"name": int64(1)},
		"below min":         {"name": "n", "count": int64(0)},
		"above max":         {"name": "n", "count": int64(9)},
		"not allowed":       {"name": "n", "sku": "z"},
		"too short":         {"name": "n", "short": "a"},
		"too long":          {"name": "n", "short": "abcde"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := tpl.NewSession(ptrEnv(), provided)

			var terr *Error
			if !errors.As(err, &terr) || terr.Code != CodeInvalidTemplate {
				t.Errorf("NewSession(%v) = %v, want InvalidTemplate", provided, err)
			}
		})
	}
}

func TestVariables(t *testing.T) {
	doc := `{"$schema":"s","contentVersion":"1","resources":[],
		"parameters":{"prefix":{"type":"string","defaultValue":"app"}},
		"variables":{
			"name":"[concat(parameters('prefix'), '-', variables('suffix'))]",
			"suffix":"[toLower('X')]",
			"nested":{"a":"[variables('name')]"},
			"copy":[{"name":"ports","count":3,"input":"[add(copyIndex('ports'), 80)]"}]},
		"outputs":{
			"name":{"type":"string","value":"[variables('name')]"},
			"ports":{"type":"array","value":"[variables('ports')]"},
			"nested":{"type":"object","value":"[variables('nested')]"}}}`

	s := mustSession(t, doc, nil)

	out, err := s.Outputs()
	if err != nil {
		t.Fatal(err)
	}

	if out["name"].Value != "app-x" {
		t.Errorf("name = %v", out["name"].Value)
	}

	if !reflect.DeepEqual(out["ports"].Value, []any{int64(80), int64(81), int64(82)}) {
		t.Errorf("ports = %v", out["ports"].Value)
	}

	if !reflect.DeepEqual(out["nested"].Value, map[string]any{"a": "app-x"}) {
		t.Errorf("nested = %v", out["nested"].Value)
	}

	if out["ports"].Type != "Array" || out["name"].Type != "String" || out["nested"].Type != "Object" {
		t.Errorf("output types = %s/%s/%s", out["name"].Type, out["ports"].Type, out["nested"].Type)
	}
}

func TestVariableCycleIsRejected(t *testing.T) {
	tpl, err := Parse([]byte(`{"$schema":"s","contentVersion":"1","resources":[],
		"variables":{"a":"[variables('b')]","b":"[variables('a')]"}}`))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := tpl.NewSession(ptrEnv(), nil); err == nil || !strings.Contains(err.Error(), "Circular") {
		t.Errorf("NewSession = %v, want a circular reference error", err)
	}
}

func TestOutputCondition(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[],"outputs":{
		"on":{"type":"string","condition":"[true()]","value":"yes"},
		"off":{"type":"string","condition":"[false()]","value":"no"}}}`, nil)

	out, err := s.Outputs()
	if err != nil {
		t.Fatal(err)
	}

	if _, present := out["off"]; present || out["on"].Value != "yes" {
		t.Errorf("outputs = %v, want only 'on'", out)
	}
}

func TestOutputCopy(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[],
		"parameters":{"n":{"type":"int","defaultValue":2}},
		"outputs":{
			"index":{"type":"array","copy":{"count":"[parameters('n')]","input":"[copyIndex()]"}},
			"object":{"type":"array","copy":{"count":2,"input":{"name":"[concat('sa', copyIndex(1))]","static":true}}},
			"none":{"type":"array","copy":{"count":0,"input":"[copyIndex()]"}},
			"on":{"type":"array","condition":"[true()]","copy":{"count":1,"input":"x"}},
			"off":{"type":"array","condition":"[false()]","copy":{"count":1,"input":"x"}}}}`, nil)

	got, err := s.Outputs()
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]Output{
		"index": {Type: "Array", Value: []any{int64(0), int64(1)}},
		"object": {Type: "Array", Value: []any{
			map[string]any{"name": "sa1", "static": true}, map[string]any{"name": "sa2", "static": true},
		}},
		"none": {Type: "Array", Value: []any{}},
		"on":   {Type: "Array", Value: []any{"x"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("outputs = %v, want %v", got, want)
	}
}

func TestOutputCopyErrors(t *testing.T) {
	for name, tc := range map[string]struct{ loop, want string }{
		"not an object":   {`[{"count":2,"input":"x"}]`, "output 'o' must have a copy object"},
		"no input":        {`{"count":2}`, "output 'o' must have a copy object"},
		"no count":        {`{"input":"x"}`, "must be an integer"},
		"negative count":  {`{"count":-1,"input":"x"}`, "must not be negative"},
		"too many":        {`{"count":801,"input":"x"}`, "must not exceed 800"},
		"fraction":        {`{"count":2.5,"input":"x"}`, "must be an integer"},
		"just below 0":    {`{"count":-0.5,"input":"x"}`, "must be an integer"},
		"just above 800":  {`{"count":800.5,"input":"x"}`, "must be an integer"},
		"failing input":   {`{"count":1,"input":"[parameters('nope')]"}`, "'nope' is not found"},
		"index after end": {`{"count":1,"input":"[createArray('a')[copyIndex(1)]]"}`, "index"},
	} {
		t.Run(name, func(t *testing.T) {
			s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[],"outputs":{"o":{"type":"array","copy":`+tc.loop+`}}}`, nil)

			_, err := s.Outputs()

			var terr *Error
			if !errors.As(err, &terr) || terr.Code != CodeInvalidTemplate || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Outputs() = %v, want InvalidTemplate with %q", err, tc.want)
			}
		})
	}
}

func planNames(rs []*Resource) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Name
	}

	return out
}

func TestPlanOrdersByDependsOn(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[
		{"type":"Microsoft.Compute/virtualMachines","apiVersion":"2023-03-01","name":"vm","dependsOn":["nic"]},
		{"type":"Microsoft.Network/networkInterfaces","apiVersion":"2023-04-01","name":"nic",
			"dependsOn":["[resourceId('Microsoft.Network/virtualNetworks','vnet')]"]},
		{"type":"Microsoft.Network/virtualNetworks","apiVersion":"2023-04-01","name":"vnet"}]}`, nil)

	plan, err := s.Plan()
	if err != nil {
		t.Fatal(err)
	}

	if got := planNames(plan); !reflect.DeepEqual(got, []string{"vnet", "nic", "vm"}) {
		t.Errorf("order = %v, want [vnet nic vm]", got)
	}
}

func TestPlanDependencyErrors(t *testing.T) {
	for name, doc := range map[string]string{
		"unknown name": `{"$schema":"s","contentVersion":"1","resources":[
			{"type":"A.B/c","apiVersion":"1","name":"x","dependsOn":["ghost"]}]}`,
		"cycle": `{"$schema":"s","contentVersion":"1","resources":[
			{"type":"A.B/c","apiVersion":"1","name":"x","dependsOn":["y"]},
			{"type":"A.B/c","apiVersion":"1","name":"y","dependsOn":["x"]}]}`,
		"object name": `{"$schema":"s","contentVersion":"1","resources":[
			{"type":"A.B/c","apiVersion":"1","name":"[createObject('a','b')]"}]}`,
		"array resource group": `{"$schema":"s","contentVersion":"1","resources":[
			{"type":"A.B/c","apiVersion":"1","name":"x","resourceGroup":"[createArray('a')]"}]}`,
		"missing apiVersion": `{"$schema":"s","contentVersion":"1","resources":[{"type":"A.B/c","name":"x"}]}`,
		"bad segments":       `{"$schema":"s","contentVersion":"1","resources":[{"type":"A.B/c/d","apiVersion":"1","name":"x"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := mustSession(t, doc, nil)
			if _, err := s.Plan(); err == nil {
				t.Errorf("Plan succeeded, want an error")
			}
		})
	}
}

func TestPlanExternalResourceIDDependencyIsIgnored(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[
		{"type":"A.B/c","apiVersion":"1","name":"x","dependsOn":["/subscriptions/s/resourceGroups/r/providers/A.B/c/outside"]}]}`, nil)

	plan, err := s.Plan()
	if err != nil || len(plan) != 1 || len(plan[0].DependsOn) != 0 {
		t.Errorf("Plan = %v, %v", plan, err)
	}
}

func TestPlanCopyLoopAndCondition(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","parameters":{"n":{"type":"int","defaultValue":3},
		"deploy":{"type":"bool","defaultValue":false}},
		"resources":[
		{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"[concat('sa', copyIndex(1))]",
			"copy":{"name":"sa-loop","count":"[parameters('n')]"},"location":"[resourceGroup().location]",
			"tags":{"idx":"[string(copyIndex())]"},"properties":{"copy":[{"name":"rules","count":2,"input":"[concat('r', copyIndex('rules'))]"}]}},
		{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"skipped","condition":"[parameters('deploy')]"},
		{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"after","dependsOn":["sa-loop"]}]}`, nil)

	plan, err := s.Plan()
	if err != nil {
		t.Fatal(err)
	}

	if got := planNames(plan); !reflect.DeepEqual(got, []string{"sa1", "sa2", "sa3", "after"}) {
		t.Fatalf("plan = %v, want sa1 sa2 sa3 after", got)
	}

	if len(plan[3].DependsOn) != 3 {
		t.Errorf("after dependsOn = %v, want the 3 loop instances", plan[3].DependsOn)
	}

	body, err := s.Body(plan[1])
	if err != nil {
		t.Fatal(err)
	}

	if body["location"] != "westus2" || body["tags"].(map[string]any)["idx"] != "1" { //nolint:errcheck,forcetypeassert // test
		t.Errorf("body = %v", body)
	}

	rules := body["properties"].(map[string]any)["rules"] //nolint:errcheck,forcetypeassert // test
	if !reflect.DeepEqual(rules, []any{"r0", "r1"}) {
		t.Errorf("property copy = %v", rules)
	}

	for _, banned := range []string{"name", "type", "apiVersion", "copy", "dependsOn", "condition"} {
		if _, present := body[banned]; present {
			t.Errorf("body still carries template-only key %q", banned)
		}
	}
}

func TestPlanNestedChildResources(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[
		{"type":"Microsoft.Network/virtualNetworks","apiVersion":"2023-04-01","name":"vnet","resources":[
			{"type":"subnets","apiVersion":"2023-04-01","name":"sn1","properties":{"addressPrefix":"10.0.0.0/24"}}]}]}`, nil)

	plan, err := s.Plan()
	if err != nil {
		t.Fatal(err)
	}

	if len(plan) != 2 || plan[1].Type != "Microsoft.Network/virtualNetworks/subnets" || plan[1].Name != "vnet/sn1" {
		t.Fatalf("plan = %+v", plan)
	}

	want := "/subscriptions/" + testSub + "/resourceGroups/rg1/providers/Microsoft.Network/virtualNetworks/vnet/subnets/sn1"
	if plan[1].ID != want {
		t.Errorf("child id = %s, want %s", plan[1].ID, want)
	}

	if !reflect.DeepEqual(plan[1].DependsOn, []string{plan[0].ID}) {
		t.Errorf("child dependsOn = %v, want its parent", plan[1].DependsOn)
	}

	body, err := s.Body(plan[0])
	if err != nil {
		t.Fatal(err)
	}

	if _, present := body["resources"]; present {
		t.Errorf("parent body still carries nested resources")
	}
}

func TestPlanCrossResourceGroupScope(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[
		{"type":"A.B/c","apiVersion":"1","name":"x","resourceGroup":"other","subscriptionId":"sub9"}]}`, nil)

	plan, err := s.Plan()
	if err != nil {
		t.Fatal(err)
	}

	if plan[0].ResourceGroup != "other" || plan[0].Subscription != "sub9" ||
		plan[0].ID != "/subscriptions/sub9/resourceGroups/other/providers/A.B/c/x" {
		t.Errorf("plan[0] = %+v", plan[0])
	}
}

func TestInnerScopeNestedDeploymentKeepsItsTemplate(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","parameters":{"p":{"type":"string","defaultValue":"outer"}},"resources":[
		{"type":"Microsoft.Resources/deployments","apiVersion":"2022-09-01","name":"mod","properties":{
			"mode":"Incremental","expressionEvaluationOptions":{"scope":"inner"},
			"parameters":{"v":{"value":"[parameters('p')]"}},
			"template":{"resources":[{"name":"[parameters('v')]"}]}}}]}`, nil)

	plan, err := s.Plan()
	if err != nil {
		t.Fatal(err)
	}

	body, err := s.Body(plan[0])
	if err != nil {
		t.Fatal(err)
	}

	props := body["properties"].(map[string]any) //nolint:errcheck,forcetypeassert // test

	params := props["parameters"].(map[string]any)["v"].(map[string]any) //nolint:errcheck,forcetypeassert // test
	if params["value"] != "outer" {
		t.Errorf("outer parameter value = %v, want it evaluated in the outer scope", params["value"])
	}

	tpl, _ := props["template"].(map[string]any)
	res, _ := tpl["resources"].([]any)
	first, _ := res[0].(map[string]any)

	if first["name"] != "[parameters('v')]" {
		t.Errorf("inner template was evaluated by the outer scope: %v", first["name"])
	}
}

func TestTemplateHashIsStable(t *testing.T) {
	a, _ := Parse([]byte(`{"$schema":"s","contentVersion":"1","resources":[],"variables":{"a":1,"b":2}}`))
	b, _ := Parse([]byte(`{"variables":{"b":2,"a":1},"resources":[],"contentVersion":"1","$schema":"s"}`))
	c, _ := Parse([]byte(`{"$schema":"s","contentVersion":"2","resources":[]}`))

	if a.Hash() != b.Hash() {
		t.Errorf("hash differs for key order only")
	}

	if a.Hash() == c.Hash() {
		t.Errorf("hash equal for different templates")
	}
}

func TestPlanAddsImplicitDependencyForReference(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[
		{"type":"Microsoft.Network/virtualNetworks","apiVersion":"2023-04-01","name":"vnet",
			"tags":{"blob":"[reference('sa1').primaryEndpoints.blob]"}},
		{"type":"Microsoft.Network/networkInterfaces","apiVersion":"2023-04-01","name":"nic",
			"properties":{"k":"[listKeys(resourceId('Microsoft.Storage/storageAccounts','sa1'), '2023-01-01').keys[0].value]"}},
		{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"sa1"}]}`, nil)

	plan, err := s.Plan()
	if err != nil {
		t.Fatal(err)
	}

	if got := planNames(plan); !reflect.DeepEqual(got, []string{"sa1", "vnet", "nic"}) {
		t.Errorf("order = %v, want sa1 first", got)
	}
}

func TestPlanImplicitDependencyCycleIsRejected(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[
		{"type":"A.B/c","apiVersion":"1","name":"x","tags":{"t":"[reference('y').p]"}},
		{"type":"A.B/c","apiVersion":"1","name":"y","tags":{"t":"[reference('x').p]"}}]}`, nil)

	if _, err := s.Plan(); err == nil || !strings.Contains(err.Error(), "Circular") {
		t.Errorf("Plan = %v, want a circular dependency error", err)
	}
}

func TestPlanIgnoresReferenceToResourceOutsideTemplate(t *testing.T) {
	s := mustSession(t, `{"$schema":"s","contentVersion":"1","resources":[
		{"type":"A.B/c","apiVersion":"1","name":"x","tags":{"t":"[reference(resourceId('A.B/c','elsewhere'), '1').p]"}}]}`, nil)

	if plan, err := s.Plan(); err != nil || len(plan) != 1 {
		t.Errorf("Plan = %v, %v", plan, err)
	}
}

func subscriptionScopeContext(t *testing.T) *Context {
	t.Helper()

	tpl, err := Parse([]byte(`{"$schema":"s","contentVersion":"1.0.0.0","resources":[]}`))
	if err != nil {
		t.Fatal(err)
	}

	s, err := tpl.NewSession(&Env{Subscription: testSub, Location: "westus", DeploymentName: "d", Mode: "Incremental"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	return s.c
}

func TestScopeFunctionsAtSubscriptionScope(t *testing.T) {
	c := subscriptionScopeContext(t)
	sub := "/subscriptions/" + testSub

	for expr, want := range map[string]any{
		"[resourceId('Microsoft.Resources/resourceGroups', 'g')]":                    sub + "/resourceGroups/g",
		"[resourceId('" + testSub + "', 'Microsoft.Resources/resourceGroups', 'g')]": sub + "/resourceGroups/g",
		"[resourceId('g', 'Microsoft.Storage/storageAccounts', 'sa')]":               sub + "/resourceGroups/g/providers/Microsoft.Storage/storageAccounts/sa",
		"[subscriptionResourceId('Microsoft.Authorization/roleAssignments', 'a')]":   sub + "/providers/Microsoft.Authorization/roleAssignments/a",
		"[resourceGroup('g').id]": sub + "/resourceGroups/g",
		"[deployment().location]": "westus",
	} {
		got, err := evalString(t, c, expr)
		if err != nil || got != want {
			t.Errorf("%s = %v, %v; want %v", expr, got, err, want)
		}
	}

	for _, expr := range []string{
		"[resourceGroup()]",
		"[resourceGroup().name]",
		"[resourceId('Microsoft.Storage/storageAccounts', 'sa')]",
		"[resourceId('a', 'b', 'Microsoft.Resources/resourceGroups', 'g')]",
	} {
		if _, err := evalString(t, c, expr); err == nil {
			t.Errorf("%s was accepted at subscription scope", expr)
		}
	}
}

func TestSubscriptionScopeResourceTypes(t *testing.T) {
	plan := func(res string) error {
		tpl, err := Parse([]byte(`{"$schema":"s","contentVersion":"1.0.0.0","resources":[` + res + `]}`))
		if err != nil {
			return err
		}

		s, err := tpl.NewSession(&Env{Subscription: testSub, Location: "eastus", DeploymentName: "d", Mode: "Incremental"}, nil)
		if err != nil {
			return err
		}

		_, err = s.Plan()

		return err
	}

	ok := []string{
		`{"type":"Microsoft.Resources/resourceGroups","apiVersion":"2021-04-01","name":"g","location":"eastus"}`,
		`{"type":"Microsoft.Authorization/roleAssignments","apiVersion":"2022-04-01","name":"a"}`,
		`{"type":"Microsoft.Resources/deployments","apiVersion":"2022-09-01","name":"n","properties":{}}`,
		`{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"sa","resourceGroup":"g"}`,
	}
	for _, r := range ok {
		if err := plan(r); err != nil {
			t.Errorf("%s: %v", r, err)
		}
	}

	if err := plan(`{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"sa"}`); err == nil {
		t.Error("a storage account without a resource group was accepted at subscription scope")
	}
}
