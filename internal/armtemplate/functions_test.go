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
