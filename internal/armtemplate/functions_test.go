package armtemplate

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testSub = "00000000-0000-0000-0000-0000000000aa"

func testContext(t *testing.T) *Context {
	t.Helper()

	tpl, err := Parse([]byte(`{"$schema":"s","contentVersion":"1.0.0.0","resources":[],
		"variables":{"v":"var-value","obj":{"a":{"b":7}},"arr":["x","y","z"]},
		"parameters":{"p":{"type":"string","defaultValue":"param-value"}}}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	s, err := tpl.NewSession(&Env{
		Subscription: testSub, TenantID: "tenant-1", ResourceGroup: "rg1", Location: "eastus",
		DeploymentName: "dep", Mode: "Incremental", Tags: map[string]string{"env": "dev"},
		Start: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
	}, nil)
	if err != nil {
		t.Fatalf("session: %v", err)
	}

	return s.c
}

func evalString(t *testing.T, c *Context, expr string) (any, error) {
	t.Helper()

	return c.evalValue(expr)
}

type fnCase struct {
	expr string
	want any
}

func runCases(t *testing.T, cases []fnCase) {
	t.Helper()

	c := testContext(t)

	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			got, err := evalString(t, c, tc.expr)
			if err != nil {
				t.Fatalf("eval %s: %v", tc.expr, err)
			}

			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("eval %s = %#v, want %#v", tc.expr, got, tc.want)
			}
		})
	}
}

func TestStringFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[concat('a','b','c')]", "abc"},
		{"[concat('n', 5)]", "n5"},
		{"[concat(createArray(1,2), createArray(3))]", []any{int64(1), int64(2), int64(3)}},
		{"[format('{0}-{1}', 'a', 2)]", "a-2"},
		{"[format('{{0}} {0}', 'x')]", "{0} x"},
		{"[format('{0:D3}', 7)]", "007"},
		{"[toLower('AbC')]", "abc"},
		{"[toUpper('AbC')]", "ABC"},
		{"[trim('  hi ')]", "hi"},
		{"[string(true())]", "True"},
		{"[string(42)]", "42"},
		{"[replace('a-b-c','-','_')]", "a_b_c"},
		{"[split('a,b,c',',')]", []any{"a", "b", "c"}},
		{"[join('-', createArray('a','b'))]", "a-b"},
		{"[substring('abcdef',1,3)]", "bcd"},
		{"[substring('abcdef',2)]", "cdef"},
		{"[startsWith('Hello','he')]", true},
		{"[endsWith('Hello','LO')]", true},
		{"[indexOf('hello','LL')]", int64(2)},
		{"[lastIndexOf('hello','l')]", int64(3)},
		{"[padLeft('7',3,'0')]", "007"},
		{"[base64('hi')]", "aGk="},
		{"[base64ToString('aGk=')]", "hi"},
		{"[json('{\"a\":1}')]", map[string]any{"a": int64(1)}},
		{"[uniqueString('a','b')]", uniqueString([]any{"a", "b"})},
		{"[utcNow('yyyy-MM-dd')]", "2026-03-04"},
		{"[utcNow()]", "20260304T050607Z"},
		{"[[literal]", "[literal]"},
		{"plain", "plain"},
	})
}

func TestUniqueStringIsDeterministic(t *testing.T) {
	a := uniqueString([]any{"rg", "sub"})
	b := uniqueString([]any{"rg", "sub"})
	other := uniqueString([]any{"rg", "sub2"})

	if a != b {
		t.Errorf("uniqueString not deterministic: %q vs %q", a, b)
	}

	if a == other {
		t.Errorf("uniqueString collided for different inputs: %q", a)
	}

	if len(a) != uniqueStringLen {
		t.Errorf("uniqueString length = %d, want %d", len(a), uniqueStringLen)
	}

	if a != strings.ToLower(a) {
		t.Errorf("uniqueString %q is not lower case", a)
	}
}

func TestGuid(t *testing.T) {
	c := testContext(t)

	a, _ := evalString(t, c, "[guid('x','y')]")
	b, _ := evalString(t, c, "[guid('x','y')]")

	if a != b {
		t.Errorf("guid not deterministic")
	}

	g := a.(string) //nolint:errcheck,forcetypeassert // test
	if len(g) != 36 || strings.Count(g, "-") != 4 {
		t.Errorf("guid %q is not UUID shaped", g)
	}

	n1, _ := evalString(t, c, "[newGuid()]")
	n2, _ := evalString(t, c, "[newGuid()]")

	if n1 == n2 {
		t.Errorf("newGuid returned the same value twice")
	}
}

func TestLogicFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[if(true(), 'yes', 'no')]", "yes"},
		{"[if(false(), 'yes', 'no')]", "no"},
		{"[if(true(), 'ok', parameters('missing'))]", "ok"},
		{"[equals(1, 1)]", true},
		{"[equals('a', 'b')]", false},
		{"[equals(createArray(1,2), createArray(1,2))]", true},
		{"[not(true())]", false},
		{"[and(true(), true())]", true},
		{"[and(false(), parameters('missing'))]", false},
		{"[or(false(), true())]", true},
		{"[or(true(), parameters('missing'))]", true},
		{"[coalesce(null(), 'b')]", "b"},
		{"[bool('true')]", true},
		{"[bool(0)]", false},
		{"[empty('')]", true},
		{"[empty('x')]", false},
		{"[greater(2, 1)]", true},
		{"[greaterOrEquals(1, 1)]", true},
		{"[less('a', 'b')]", true},
		{"[lessOrEquals(3, 2)]", false},
	})
}

func TestMathFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[add(1, 2)]", int64(3)},
		{"[sub(5, 2)]", int64(3)},
		{"[mul(3, 4)]", int64(12)},
		{"[div(9, 2)]", int64(4)},
		{"[mod(9, 4)]", int64(1)},
		{"[int('12')]", int64(12)},
		{"[min(3, 1, 2)]", int64(1)},
		{"[max(createArray(3, 9, 2))]", int64(9)},
		{"[range(2, 3)]", []any{int64(2), int64(3), int64(4)}},
	})
}

func TestCollectionFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[length('abcd')]", int64(4)},
		{"[length(createArray(1,2,3))]", int64(3)},
		{"[length(variables('obj'))]", int64(1)},
		{"[contains('hello', 'ell')]", true},
		{"[contains(createArray('a','b'), 'b')]", true},
		{"[contains(variables('obj'), 'A')]", true},
		{"[union(createArray(1,2), createArray(2,3))]", []any{int64(1), int64(2), int64(3)}},
		{"[union(createObject('a',1), createObject('b',2))]", map[string]any{"a": int64(1), "b": int64(2)}},
		{"[first(variables('arr'))]", "x"},
		{"[last(variables('arr'))]", "z"},
		{"[first('hello')]", "h"},
		{"[take(variables('arr'), 2)]", []any{"x", "y"}},
		{"[skip(variables('arr'), 2)]", []any{"z"}},
		{"[take('hello', 2)]", "he"},
		{"[array('x')]", []any{"x"}},
		{"[variables('obj').a.b]", int64(7)},
		{"[variables('arr')[1]]", "y"},
		{"[variables('obj')['a']['b']]", int64(7)},
	})
}

func TestScopeFunctions(t *testing.T) {
	prefix := "/subscriptions/" + testSub + "/resourceGroups/rg1"

	runCases(t, []fnCase{
		{"[resourceGroup().location]", "eastus"},
		{"[resourceGroup().name]", "rg1"},
		{"[resourceGroup().id]", prefix},
		{"[resourceGroup().tags.env]", "dev"},
		{"[subscription().subscriptionId]", testSub},
		{"[subscription().id]", "/subscriptions/" + testSub},
		{"[subscription().tenantId]", "tenant-1"},
		{"[deployment().name]", "dep"},
		{"[parameters('p')]", "param-value"},
		{"[variables('v')]", "var-value"},
		{"[resourceId('Microsoft.Storage/storageAccounts', 'sa1')]", prefix + "/providers/Microsoft.Storage/storageAccounts/sa1"},
		{"[resourceId('rg2', 'Microsoft.Storage/storageAccounts', 'sa1')]",
			"/subscriptions/" + testSub + "/resourceGroups/rg2/providers/Microsoft.Storage/storageAccounts/sa1"},
		{"[resourceId('sub2', 'rg2', 'Microsoft.Storage/storageAccounts', 'sa1')]",
			"/subscriptions/sub2/resourceGroups/rg2/providers/Microsoft.Storage/storageAccounts/sa1"},
		{"[resourceId('Microsoft.Network/virtualNetworks/subnets', 'vnet', 'sn')]",
			prefix + "/providers/Microsoft.Network/virtualNetworks/vnet/subnets/sn"},
		{"[subscriptionResourceId('Microsoft.Authorization/roleDefinitions', 'r1')]",
			"/subscriptions/" + testSub + "/providers/Microsoft.Authorization/roleDefinitions/r1"},
	})
}

func TestFunctionErrors(t *testing.T) {
	c := testContext(t)

	for _, expr := range []string{
		"[nosuchfunction()]",
		"[parameters('missing')]",
		"[variables('missing')]",
		"[concat(]",
		"[add(1)]",
		"[div(1, 0)]",
		"[copyIndex()]",
		"[resourceId('Microsoft.Storage/storageAccounts')]",
		"[resourceId('noslash', 'x')]",
		"[variables('obj').missing]",
		"[variables('arr')[9]]",
		"[reference('x')]",
		"[substring('abc', 5)]",
		"[format('{3}', 'a')]",
		"[listKeys('x', '2021-01-01')]",
		"[concat('a') 'b']",
		"[if(true(), 'a')]",
	} {
		_, err := c.evalValue(expr)
		if err == nil {
			t.Errorf("eval %s: want an error", expr)
			continue
		}

		var terr *Error
		if !errors.As(err, &terr) {
			t.Errorf("eval %s: error %T is not *Error", expr, err)
		}
	}
}

func TestCopyIndexFunction(t *testing.T) {
	c := testContext(t)

	c.pushFrame("outer", 2)
	c.pushFrame("inner", 5)

	defer c.popFrame()
	defer c.popFrame()

	for expr, want := range map[string]int64{
		"[copyIndex()]":             5,
		"[copyIndex(1)]":            6,
		"[copyIndex('outer')]":      2,
		"[copyIndex('outer', 10)]":  12,
		"[copyIndex('INNER', 100)]": 105,
	} {
		got, err := c.evalValue(expr)
		if err != nil {
			t.Fatalf("eval %s: %v", expr, err)
		}

		if got != want {
			t.Errorf("eval %s = %v, want %d", expr, got, want)
		}
	}

	if _, err := c.evalValue("[copyIndex('nope')]"); err == nil {
		t.Errorf("copyIndex of an inactive loop should fail")
	}
}

func TestReferenceFunction(t *testing.T) {
	tpl, err := Parse([]byte(`{"$schema":"s","contentVersion":"1","resources":[
		{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"sa1"}]}`))
	if err != nil {
		t.Fatal(err)
	}

	var gotID, gotVer string

	s, err := tpl.NewSession(&Env{Subscription: testSub, ResourceGroup: "rg1", Reader: func(id, ver string) (map[string]any, error) {
		gotID, gotVer = id, ver
		return map[string]any{"properties": map[string]any{"endpoint": "https://sa1"}, "location": "eastus"}, nil
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err = s.Plan(); err != nil {
		t.Fatal(err)
	}

	byName, err := s.c.evalValue("[reference('sa1').endpoint]")
	if err != nil || byName != "https://sa1" {
		t.Fatalf("reference by name = %v, %v", byName, err)
	}

	wantID := "/subscriptions/" + testSub + "/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/sa1"
	if gotID != wantID || gotVer != "2023-01-01" {
		t.Errorf("reader got (%s, %s), want (%s, 2023-01-01)", gotID, gotVer, wantID)
	}

	full, err := s.c.evalValue("[reference(resourceId('Microsoft.Storage/storageAccounts','sa1'), '2023-01-01', 'Full').location]")
	if err != nil || full != "eastus" {
		t.Fatalf("reference Full = %v, %v", full, err)
	}

	if _, err = s.c.evalValue("[reference('unknown')]"); err == nil {
		t.Errorf("reference to a resource outside the template should fail")
	}
}

func TestSupportedListsFunctions(t *testing.T) {
	got := Supported()

	for _, want := range []string{"concat", "format", "parameters", "variables", "resourcegroup", "subscription",
		"resourceid", "uniquestring", "tolower", "toupper", "if", "equals", "length", "copyindex"} {
		found := false

		for _, g := range got {
			if g == want {
				found = true
			}
		}

		if !found {
			t.Errorf("Supported() is missing %q", want)
		}
	}
}

func TestNormalizeKeepsIntegers(t *testing.T) {
	v, err := decodeJSON([]byte(`{"a":1,"b":1.5,"c":[2]}`))
	if err != nil {
		t.Fatal(err)
	}

	b, _ := json.Marshal(v)
	if string(b) != `{"a":1,"b":1.5,"c":[2]}` {
		t.Errorf("round trip = %s", b)
	}
}

func TestProvidersFunction(t *testing.T) {
	c := testContext(t)
	c.env.Providers = func(namespace string) (Provider, bool) {
		if !strings.EqualFold(namespace, "Microsoft.Compute") {
			return Provider{}, false
		}

		return Provider{Namespace: "Microsoft.Compute", Types: []ProviderType{
			{Name: "availabilitySets", Locations: []string{"eastus"}, APIVersions: []string{"2024-07-01", "2023-09-01"}},
			{Name: "virtualMachineScaleSets", Locations: []string{"eastus", "westus"}, APIVersions: []string{"2024-03-01", "2023-09-01"}},
		}}, true
	}

	cases := []fnCase{
		{"[providers('Microsoft.Compute','virtualMachineScaleSets').apiVersions[0]]", "2024-03-01"},
		{"[providers('microsoft.compute','VIRTUALMACHINESCALESETS').locations[1]]", "westus"},
		{"[providers('Microsoft.Compute','virtualMachineScaleSets').resourceType]", "virtualMachineScaleSets"},
		{"[providers('Microsoft.Compute').namespace]", "Microsoft.Compute"},
		{"[providers('Microsoft.Compute').resourceTypes[0].resourceType]", "availabilitySets"},
		{"[length(providers('Microsoft.Compute').resourceTypes)]", int64(2)},
		{"[providers('Microsoft.Compute').resourceTypes[1].apiVersions[1]]", "2023-09-01"},
	}

	for _, tc := range cases {
		t.Run(tc.expr, func(t *testing.T) {
			got, err := c.evalValue(tc.expr)
			if err != nil {
				t.Fatalf("eval %s: %v", tc.expr, err)
			}

			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("eval %s = %#v, want %#v", tc.expr, got, tc.want)
			}
		})
	}

	for _, expr := range []string{
		"[providers('Microsoft.Foo')]",
		"[providers('Microsoft.Compute','noSuchType').apiVersions[0]]",
	} {
		if _, err := c.evalValue(expr); err == nil {
			t.Errorf("eval %s should fail", expr)
		}
	}

	// Without a catalog providers() fails rather than inventing a version.
	if _, err := testContext(t).evalValue("[providers('Microsoft.Compute','availabilitySets').apiVersions[0]]"); err == nil {
		t.Error("providers() without a catalog should fail")
	}
}

func TestNewScopeAndResourceFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[environment().name]", "AzureCloud"},
		{"[environment().resourceManager]", "https://management.azure.com/"},
		{"[tenant().tenantId]", "tenant-1"},
		{"[tenant().id]", "/tenants/tenant-1"},
		{"[managementGroup().name]", "tenant-1"},
		{"[managementGroup().id]", "/providers/Microsoft.Management/managementGroups/tenant-1"},
		{"[deployer().tenantId]", "tenant-1"},
		{"[tenantResourceId('Microsoft.Authorization/roleDefinitions','r1')]", "/providers/Microsoft.Authorization/roleDefinitions/r1"},
		{"[managementGroupResourceId('Microsoft.Authorization/policyDefinitions','p1')]",
			"/providers/Microsoft.Management/managementGroups/tenant-1/providers/Microsoft.Authorization/policyDefinitions/p1"},
		{"[managementGroupResourceId('mg-a','Microsoft.Authorization/policyDefinitions','p1')]",
			"/providers/Microsoft.Management/managementGroups/mg-a/providers/Microsoft.Authorization/policyDefinitions/p1"},
		{"[extensionResourceId(resourceGroup().id,'Microsoft.Authorization/locks','l1')]",
			"/subscriptions/" + testSub + "/resourceGroups/rg1/providers/Microsoft.Authorization/locks/l1"},
		{"[pickZones('Microsoft.Compute','virtualMachines','eastus')]", []any{"1"}},
		{"[pickZones('Microsoft.Compute','virtualMachines','eastus',2,1)]", []any{"2", "3"}},
		{"[pickZones('Microsoft.Cdn','profiles','westus2')]", []any{}},
		{"[pickZones('Microsoft.Compute','virtualMachines','westus')]", []any{}},
	})

	c := testContext(t)
	for _, bad := range []string{
		"[pickZones('Microsoft.Compute','virtualMachines','eastus',2,2)]",
		"[pickZones('Microsoft.Compute','virtualMachines','eastus',4)]",
		"[pickZones('Microsoft.Compute','virtualMachines','eastus',0)]",
		"[pickZones('Microsoft.Compute','virtualMachines','eastus',1,-1)]",
		"[pickZones('Microsoft.Compute','virtualMachines','eastus',9223372036854775807)]",
	} {
		if _, err := c.evalValue(bad); err == nil {
			t.Errorf("eval %s should fail", bad)
		}
	}

	catalogCtx := testContext(t)
	catalogCtx.env.Providers = func(namespace string) (Provider, bool) {
		if strings.EqualFold(namespace, "Microsoft.Compute") {
			return Provider{
				Namespace: "Microsoft.Compute",
				Types:     []ProviderType{{Name: "virtualMachines", Locations: []string{"eastus", "westus", "westeurope"}}},
			}, true
		}

		return Provider{
			Namespace: "Microsoft.Custom",
			Types:     []ProviderType{{Name: "globalOnly", Locations: []string{"global"}}},
		}, strings.EqualFold(namespace, "Microsoft.Custom")
	}

	if got, err := catalogCtx.evalValue("[pickZones('Microsoft.Compute','virtualMachines','westus2')]"); err != nil || !reflect.DeepEqual(got, []any{"1"}) {
		t.Errorf("pickZones westus2 with abbreviated catalog = (%#v, %v), want ([1], nil)", got, err)
	}

	if got, err := catalogCtx.evalValue("[pickZones('Microsoft.Custom','globalOnly','westus2')]"); err != nil || !reflect.DeepEqual(got, []any{}) {
		t.Errorf("pickZones globalOnly = (%#v, %v), want ([], nil)", got, err)
	}
}

func TestListKeysAndListActions(t *testing.T) {
	tpl, err := Parse([]byte(`{
		"$schema":"s","contentVersion":"1.0.0.0",
		"resources":[
			{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"sa1","location":"eastus"}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}

	var gotID, gotAction, gotVer string
	var gotBody map[string]any

	s, err := tpl.NewSession(&Env{
		Subscription: testSub, TenantID: "t1", ResourceGroup: "rg1", Location: "eastus",
		Start: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		List: func(id, action, apiVersion string, body map[string]any) (map[string]any, error) {
			gotID, gotAction, gotVer, gotBody = id, action, apiVersion, body
			return map[string]any{"keys": []any{map[string]any{"value": "secret-k1"}}}, nil
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Plan(); err != nil {
		t.Fatal(err)
	}

	val, err := s.c.evalValue("[listKeys(resourceId('Microsoft.Storage/storageAccounts','sa1'),'2023-01-01').keys[0].value]")
	if err != nil || val != "secret-k1" {
		t.Fatalf("listKeys = %v, %v", val, err)
	}

	wantID := "/subscriptions/" + testSub + "/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/sa1"
	if gotID != wantID || gotAction != "listKeys" || gotVer != "2023-01-01" || gotBody != nil {
		t.Errorf("listKeys call = (%s, %s, %s, %v)", gotID, gotAction, gotVer, gotBody)
	}

	if _, err := s.c.evalValue("[listAccountSas('sa1','2023-01-01',createObject('signedServices','b'))]"); err != nil {
		t.Fatalf("listAccountSas: %v", err)
	}

	if gotAction != "listAccountSas" || gotBody["signedServices"] != "b" {
		t.Errorf("listAccountSas call = (%s, %v)", gotAction, gotBody)
	}

	gotList, err := s.c.evalValue("[list(resourceId('Microsoft.Web/sites/config','app','appsettings'),'2023-12-01').keys[0].value]")
	if err != nil || gotList != "secret-k1" {
		t.Fatalf("list = (%v, %v), want (secret-k1, nil)", gotList, err)
	}

	wantAppID := "/subscriptions/" + testSub + "/resourceGroups/rg1/providers/Microsoft.Web/sites/app/config/appsettings"
	if gotID != wantAppID || gotAction != "list" || gotVer != "2023-12-01" || gotBody != nil {
		t.Errorf("list call = (%s, %s, %s, %v)", gotID, gotAction, gotVer, gotBody)
	}

	if _, err := s.c.evalValue("[listKeys('missing','2023-01-01')]"); err == nil {
		t.Error("listKeys for unknown resource should fail")
	}

	if _, err := testContext(t).evalValue("[listKeys('/subscriptions/x/providers/Microsoft.Storage/storageAccounts/sa1','2023-01-01')]"); err == nil {
		t.Error("listKeys without List caller should fail")
	}
}

func TestReferencesFunction(t *testing.T) {
	tpl, err := Parse([]byte(`{
		"$schema":"s","contentVersion":"1.0.0.0",
		"resources":[
			{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"[concat('sa', copyIndex())]","location":"eastus",
			 "copy":{"name":"stLoop","count":2}}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}

	s, err := tpl.NewSession(&Env{
		Subscription: testSub, TenantID: "t1", ResourceGroup: "rg1", Location: "eastus",
		Start: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		Reader: func(id, _ string) (map[string]any, error) {
			return map[string]any{"id": id, "properties": map[string]any{"endpoint": "https://" + id}}, nil
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Plan(); err != nil {
		t.Fatal(err)
	}

	props, err := s.c.evalValue("[references('stLoop')]")
	if err != nil {
		t.Fatalf("references: %v", err)
	}

	wantProps := []any{
		map[string]any{"endpoint": "https:///subscriptions/" + testSub + "/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/sa0"},
		map[string]any{"endpoint": "https:///subscriptions/" + testSub + "/resourceGroups/rg1/providers/Microsoft.Storage/storageAccounts/sa1"},
	}
	if !reflect.DeepEqual(props, wantProps) {
		t.Fatalf("references = %#v, want %#v", props, wantProps)
	}

	full, err := s.c.evalValue("[references('stLoop','Full')[1].id]")
	if err != nil || !strings.HasSuffix(toStr(full), "/sa1") {
		t.Fatalf("references Full[1].id = %v, %v", full, err)
	}

	if _, err := s.c.evalValue("[references('missingLoop')]"); err == nil {
		t.Error("references for unknown loop should fail")
	}

	emptyTpl, err := Parse([]byte(`{
		"$schema":"s","contentVersion":"1.0.0.0",
		"resources":[
			{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"[concat('sa', copyIndex())]","location":"eastus",
			 "copy":{"name":"zeroLoop","count":0}},
			{"type":"Microsoft.Storage/storageAccounts","apiVersion":"2023-01-01","name":"[concat('sb', copyIndex())]","location":"eastus",
			 "condition":false,"copy":{"name":"skippedLoop","count":2}}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}

	emptySess, err := emptyTpl.NewSession(&Env{
		Subscription: testSub, TenantID: "t1", ResourceGroup: "rg1", Location: "eastus",
		Start: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		Reader: func(id, _ string) (map[string]any, error) {
			return map[string]any{"id": id}, nil
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := emptySess.Plan(); err != nil {
		t.Fatal(err)
	}

	for _, expr := range []string{"[references('zeroLoop')]", "[references('skippedLoop')]"} {
		got, err := emptySess.c.evalValue(expr)
		if err != nil || !reflect.DeepEqual(got, []any{}) {
			t.Errorf("%s = (%#v, %v), want ([], nil)", expr, got, err)
		}
	}
}

func TestURIStringAndMathFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[uri('https://a/','b')]", "https://a/b"},
		{"[uri('http://contoso.org/firstpath/','/myscript.sh')]", "http://contoso.org/firstpath/myscript.sh"},
		{"[uri('https://example.com/templates/','/scripts:v1.sh')]", "https://example.com/templates/scripts:v1.sh"},
		{"[uri('https://example.com/templates/','/2027:release.sh')]", "https://example.com/templates/2027:release.sh"},
		{"[uri('https://a/dir/file','other')]", "https://a/dir/other"},
		{"[uriComponent('a b/c?d=e&f~g-h_i.j')]", "a%20b%2Fc%3Fd%3De%26f~g-h_i.j"},
		{"[dataUri('Hello')]", "data:text/plain;charset=utf8;base64,SGVsbG8="},
		{"[base64ToJson('eyJhIjoxfQ==')]", map[string]any{"a": int64(1)}},
		{"[base64ToJson(base64('{\"a\":1}  '))]", map[string]any{"a": int64(1)}},
		{"[buildUri(createObject('scheme','https','host','example.com'))]", "https://example.com/"},
		{"[buildUri(createObject('scheme','https','host','example.com','port',8443,'path','a/b','query','?k=v','fragment','#sec'))]",
			"https://example.com:8443/a/b?k=v#sec"},
		{"[float(3)]", float64(3)},
		{"[float('3.5')]", float64(3.5)},
	})

	c := testContext(t)
	for _, bad := range []string{
		"[uri('relative/base','b')]",
		"[base64ToJson('not-base64!')]",
		"[base64ToJson('bm90LWpzb24=')]",
		"[base64ToJson(base64('{\"a\":1} garbage'))]",
		"[base64ToJson(base64('{\"a\":1}{\"b\":2}'))]",
		"[buildUri(createObject('scheme','https'))]",
		"[float('NaN')]",
		"[float('abc')]",
	} {
		if _, err := c.evalValue(bad); err == nil {
			t.Errorf("eval %s should fail", bad)
		}
	}
}

func TestCollectionExtensionFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[intersection(createArray(1,2,3,2),createArray(2,3,4))]", []any{int64(2), int64(3)}},
		{"[intersection(createArray(9007199254740992),createArray(9007199254740993))]", []any{}},
		{"[intersection(createArray(9007199254740993),createArray(9007199254740993))]", []any{int64(9007199254740993)}},
		{"[intersection(createObject('a',1,'b',2),createObject('a',1,'b',3,'c',4))]", map[string]any{"a": int64(1)}},
		{"[intersection(createObject('a',1),createObject('A',1))]", map[string]any{}},
		{"[intersection(createObject('k',9007199254740992),createObject('k',9007199254740993))]", map[string]any{}},
		{"[flatten(createArray(createArray(1,2),createArray(3,4)))]", []any{int64(1), int64(2), int64(3), int64(4)}},
		{"[items(createObject('b',2,'a',1))]", []any{
			map[string]any{"key": "a", "value": int64(1)},
			map[string]any{"key": "b", "value": int64(2)},
		}},
		{"[objectKeys(createObject('b',2,'a',1))]", []any{"a", "b"}},
		{"[shallowMerge(createArray(createObject('a',1,'b',2),createObject('b',3,'c',4)))]",
			map[string]any{"a": int64(1), "b": int64(3), "c": int64(4)}},
		{"[tryGet(tryGet(variables('obj'),'a'),'b')]", int64(7)},
		{"[tryGet(tryGet(variables('obj'),'a'),'missing')]", nil},
		{"[tryGet(variables('arr'),1)]", "y"},
		{"[tryGet(variables('arr'),9)]", nil},
		{"[indexFromEnd(variables('arr'),1)]", "z"},
		{"[indexFromEnd(variables('arr'),3)]", "x"},
	})

	c := testContext(t)
	for _, bad := range []string{
		"[flatten(createArray(createArray(1,2),3))]",
		"[tryGet(variables('obj'),'a','b')]",
		"[indexFromEnd(variables('arr'),0)]",
		"[indexFromEnd(variables('arr'),4)]",
		"[indexFromEnd('abcd',2)]",
	} {
		if _, err := c.evalValue(bad); err == nil {
			t.Errorf("eval %s should fail", bad)
		}
	}
}

func TestDateTimeFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[dateTimeAdd('2026-01-01T00:00:00Z','P1Y2M3DT4H5M6S')]", "2027-03-05T04:05:06Z"},
		{"[dateTimeAdd('2024-01-01T00:00:00Z','P1Y')]", "2024-12-31T00:00:00Z"},
		{"[dateTimeAdd('2023-02-01T00:00:00Z','P1M')]", "2023-03-03T00:00:00Z"},
		{"[dateTimeAdd('2026-01-01T00:00:00+02:00','PT0S')]", "2026-01-01T00:00:00+02:00"},
		{"[dateTimeAdd('2026-01-01T00:00:00.123Z','PT1S')]", "2026-01-01T00:00:01.123Z"},
		{"[dateTimeAdd('2026-01-10T00:00:00Z','-P2D')]", "2026-01-08T00:00:00Z"},
		{"[dateTimeAdd('2026-01-01T00:00:00Z','P1W','yyyy-MM-dd')]", "2026-01-08"},
		{"[dateTimeAdd('2026-01-01T00:00:00Z','P1D','R')]", "Fri, 02 Jan 2026 00:00:00 GMT"},
		{"[dateTimeAdd('2026-01-01T00:00:00.250Z','P1D','yyyy-MM-ddTHH:mm:ss.fffZ')]", "2026-01-02T00:00:00.250Z"},
		{"[dateTimeAdd('2026-01-01T00:00:00Z','PT2628000H')]", "2325-10-21T00:00:00Z"},
		{"[dateTimeAdd('2026-01-01T00:00:00Z','P109500D')]", "2325-10-21T00:00:00Z"},
		{"[dateTimeAdd('20260101T000000Z','P1D')]", "20260102T000000Z"},
		{"[dateTimeToEpoch('1970-01-01T00:01:00Z')]", int64(60)},
		{"[dateTimeToEpoch(dateTimeAdd(utcNow(),'P1Y'))]", time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC).Unix()},
		{"[dateTimeFromEpoch(60)]", "1970-01-01T00:01:00Z"},
	})

	c := testContext(t)
	for _, bad := range []string{
		"[dateTimeAdd('bad','P1D')]",
		"[dateTimeAdd('2026-01-01T00:00:00Z','P')]",
		"[dateTimeToEpoch('bad')]",
	} {
		if _, err := c.evalValue(bad); err == nil {
			t.Errorf("eval %s should fail", bad)
		}
	}
}

func TestCIDRFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[parseCidr('10.144.0.0/20')]", map[string]any{
			"network":     "10.144.0.0",
			"netmask":     "255.255.240.0",
			"broadcast":   "10.144.15.255",
			"firstUsable": "10.144.0.1",
			"lastUsable":  "10.144.15.254",
			"cidr":        int64(20),
		}},
		{"[parseCidr('10.0.0.4/31').firstUsable]", "10.0.0.4"},
		{"[parseCidr('10.0.0.5/32').lastUsable]", "10.0.0.5"},
		{"[parseCidr('2001:db8::/64').network]", "2001:db8::"},
		{"[tryGet(parseCidr('2001:db8::/64'),'broadcast')]", nil},
		{"[cidrSubnet('10.144.0.0/20',24,1)]", "10.144.1.0/24"},
		{"[cidrSubnet('2001:db8::/48',64,2)]", "2001:db8:0:2::/64"},
		{"[cidrHost('10.144.0.0/24',0)]", "10.144.0.1"},
		{"[cidrHost('10.144.0.0/24',253)]", "10.144.0.254"},
		{"[cidrHost('2001:db8::/64',0)]", "2001:db8::1"},
		{"[cidrHost('2001:db8::/64',5)]", "2001:db8::6"},
		{"[cidrHost('fdad:3236:5555:3000::/52',0)]", "fdad:3236:5555:3000::1"},
	})

	c := testContext(t)
	for _, bad := range []string{
		"[parseCidr('not-a-cidr')]",
		"[cidrSubnet('10.0.0.0/24',16,0)]",
		"[cidrSubnet('10.0.0.0/24',26,4)]",
		"[cidrHost('10.0.0.0/24',254)]",
		"[cidrHost('10.0.0.0/31',0)]",
		"[cidrHost('10.0.0.0/32',0)]",
	} {
		if _, err := c.evalValue(bad); err == nil {
			t.Errorf("eval %s should fail", bad)
		}
	}
}

func TestLambdaFunctions(t *testing.T) {
	runCases(t, []fnCase{
		{"[filter(createArray(1,2,3,4),lambda('x',greater(lambdaVariables('x'),2)))]", []any{int64(3), int64(4)}},
		{"[map(createArray(1,2,3),lambda('x','i',add(lambdaVariables('x'),lambdaVariables('i'))))]", []any{int64(1), int64(3), int64(5)}},
		{"[reduce(createArray(1,2,3,4),0,lambda('cur','next',add(lambdaVariables('cur'),lambdaVariables('next'))))]", int64(10)},
		{"[sort(createArray(3,1,2),lambda('a','b',less(lambdaVariables('a'),lambdaVariables('b'))))]", []any{int64(1), int64(2), int64(3)}},
		{"[toObject(createArray(createObject('k','a','v',1),createObject('k','b','v',2)),lambda('x',lambdaVariables('x').k),lambda('x',lambdaVariables('x').v))]",
			map[string]any{"a": int64(1), "b": int64(2)}},
		{"[mapValues(createObject('a',1,'b',2),lambda('v',mul(lambdaVariables('v'),10)))]",
			map[string]any{"a": int64(10), "b": int64(20)}},
		{"[groupBy(createArray(createObject('g','a','v',1),createObject('g','b','v',2),createObject('g','a','v',3)),lambda('x',lambdaVariables('x').g))]",
			map[string]any{
				"a": []any{map[string]any{"g": "a", "v": int64(1)}, map[string]any{"g": "a", "v": int64(3)}},
				"b": []any{map[string]any{"g": "b", "v": int64(2)}},
			}},
		{"[groupBy(createArray('A','a'),lambda('x',lambdaVariables('x')))]",
			map[string]any{"A": []any{"A", "a"}}},
	})

	c := testContext(t)
	for _, bad := range []string{
		"[lambda('x',lambdaVariables('x'))]",
		"[lambdaVariables('x')]",
		"[toObject(createArray('a','a'),lambda('x',lambdaVariables('x')))]",
		"[toObject(createArray('a','A'),lambda('x',lambdaVariables('x')))]",
		"[toObject(createArray(1),lambda('x',lambdaVariables('x')))]",
		"[groupBy(createArray(1),lambda('x',lambdaVariables('x')))]",
	} {
		if _, err := c.evalValue(bad); err == nil {
			t.Errorf("eval %s should fail", bad)
		}
	}

	for _, bad := range []string{
		"[toObject(createArray(true()),lambda('x',lambdaVariables('x')))]",
		"[groupBy(createArray(true()),lambda('x',lambdaVariables('x')))]",
	} {
		_, err := c.evalValue(bad)
		if err == nil || !strings.Contains(err.Error(), "key selector must evaluate to a string") {
			t.Errorf("eval %s err = %v, want key selector must evaluate to a string", bad, err)
		}
	}
}
