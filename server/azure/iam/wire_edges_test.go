package iam_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	azureiam "github.com/stackshy/cloudemu/v2/providers/azure/iam"
	"github.com/stackshy/cloudemu/v2/server/azure/iam"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const (
	edgeAuth   = "/providers/Microsoft.Authorization/"
	edgeAPI    = "?api-version=2022-04-01"
	edgeRAName = "e1e1e1e1-0000-0000-0000-000000000001"
	edgeRDName = "e2e2e2e2-0000-0000-0000-000000000001"
)

type edgeReply struct {
	status int
	code   string
	body   string
}

func edgeDo(t *testing.T, ts *httptest.Server, method, path, body string) edgeReply {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = resp.Body.Close() }()

	raw, _ := io.ReadAll(resp.Body)

	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}

	_ = json.Unmarshal(raw, &env)

	return edgeReply{status: resp.StatusCode, code: env.Error.Code, body: string(raw)}
}

func newEdgeServer(t *testing.T) (*httptest.Server, *azureiam.Mock) {
	t.Helper()

	drv := azureiam.New(config.NewOptions())
	ts := httptest.NewServer(iam.New(drv))
	t.Cleanup(ts.Close)

	return ts, drv
}

func raBody(roleGUID, principal string) string {
	return `{"properties":{"roleDefinitionId":"/providers/Microsoft.Authorization/roleDefinitions/` + roleGUID +
		`","principalId":"` + principal + `"}}`
}

// TestWireRequestShapeErrors covers the verb, path and body errors of every
// Microsoft.Authorization collection the handler serves.
func TestWireRequestShapeErrors(t *testing.T) {
	ts, _ := newEdgeServer(t)

	ra := testScope + edgeAuth + "roleAssignments"
	rd := testScope + edgeAuth + "roleDefinitions"

	tests := []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"RA PUT without name", http.MethodPut, ra + edgeAPI, "{}", 405, "MethodNotAllowed"},
		{"RA DELETE without name", http.MethodDelete, ra + edgeAPI, "", 405, "MethodNotAllowed"},
		{"RA PATCH", http.MethodPatch, ra + "/" + edgeRAName + edgeAPI, "{}", 405, "MethodNotAllowed"},
		{"RA empty body", http.MethodPut, ra + "/" + edgeRAName + edgeAPI, "", 400, "InvalidBody"},
		{"RA bad JSON", http.MethodPut, ra + "/" + edgeRAName + edgeAPI, "{", 400, "InvalidBody"},
		{"RA no roleDefinitionId", http.MethodPut, ra + "/" + edgeRAName + edgeAPI,
			`{"properties":{"principalId":"p"}}`, 400, "MissingProperty"},
		{"RA no principalId", http.MethodPut, ra + "/" + edgeRAName + edgeAPI,
			`{"properties":{"roleDefinitionId":"/x/` + builtInReaderGUID + `"}}`, 400, "MissingProperty"},
		{"RA unknown role", http.MethodPut, ra + "/" + edgeRAName + edgeAPI,
			raBody("99999999-0000-0000-0000-000000000000", "p"), 400, "RoleDefinitionDoesNotExist"},
		{"RA GET missing", http.MethodGet, ra + "/" + edgeRAName + edgeAPI, "", 404, "RoleAssignmentNotFound"},
		{"RD PUT without id", http.MethodPut, rd + edgeAPI, "{}", 405, "MethodNotAllowed"},
		{"RD DELETE without id", http.MethodDelete, rd + edgeAPI, "", 405, "MethodNotAllowed"},
		{"RD PATCH", http.MethodPatch, rd + "/" + edgeRDName + edgeAPI, "{}", 405, "MethodNotAllowed"},
		{"RD bad JSON", http.MethodPut, rd + "/" + edgeRDName + edgeAPI, "nope", 400, "InvalidBody"},
		{"RD built-in PUT", http.MethodPut, rd + "/" + builtInReaderGUID + edgeAPI,
			`{"properties":{"roleName":"x"}}`, 409, "RoleDefinitionUpdateConflict"},
		{"RD built-in DELETE", http.MethodDelete, rd + "/" + builtInReaderGUID + edgeAPI, "", 409, "RoleDefinitionUpdateConflict"},
		{"deny PUT", http.MethodPut, testScope + edgeAuth + "denyAssignments/x" + edgeAPI, "{}", 405, "MethodNotAllowed"},
		{"deny GET missing", http.MethodGet, testScope + edgeAuth + "denyAssignments/x" + edgeAPI, "", 404, "DenyAssignmentNotFound"},
		{"classic POST", http.MethodPost, testScope + edgeAuth + "classicAdministrators" + edgeAPI, "{}", 405, "MethodNotAllowed"},
		{"classic item", http.MethodGet, testScope + edgeAuth + "classicAdministrators/x" + edgeAPI, "", 405, "MethodNotAllowed"},
		{"permissions PUT", http.MethodPut, testScope + edgeAuth + "permissions" + edgeAPI, "{}", 405, "MethodNotAllowed"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := edgeDo(t, ts, tc.method, tc.path, tc.body)
			if got.status != tc.status || got.code != tc.code {
				t.Fatalf("got %d %q, want %d %q (%s)", got.status, got.code, tc.status, tc.code, got.body)
			}
		})
	}
}

// TestManagementGroupAssignableScopeCoversAnyScope: CloudEmu has no
// management group hierarchy, so a role assignable at a management group may
// be assigned at the group, a subscription, a resource group or a resource,
// while a role assignable at one resource group stays confined to it.
func TestManagementGroupAssignableScopeCoversAnyScope(t *testing.T) {
	ts, _ := newEdgeServer(t)

	const mg = "/providers/Microsoft.Management/managementGroups/mg1"

	mgRole := `{"properties":{"roleName":"mg reader","permissions":[{"actions":["*/read"]}],"assignableScopes":["` + mg + `"]}}`
	if got := edgeDo(t, ts, http.MethodPut, mg+edgeAuth+"roleDefinitions/"+edgeRDName+edgeAPI, mgRole); got.status != 201 {
		t.Fatalf("create MG role: %d %s", got.status, got.body)
	}

	rgRole := `{"properties":{"roleName":"rg1 reader","permissions":[{"actions":["*/read"]}],` +
		`"assignableScopes":["` + testScope + `/resourceGroups/rg1"]}}`

	const rgRoleID = "e2e2e2e2-0000-0000-0000-000000000002"
	if got := edgeDo(t, ts, http.MethodPut, testScope+edgeAuth+"roleDefinitions/"+rgRoleID+edgeAPI, rgRole); got.status != 201 {
		t.Fatalf("create RG role: %d %s", got.status, got.body)
	}

	tests := []struct {
		name, scope, role, id string
		status                int
	}{
		{"MG role at the group", mg, edgeRDName, "f0000000-0000-0000-0000-000000000001", 201},
		{"MG role at a subscription", testScope, edgeRDName, "f0000000-0000-0000-0000-000000000002", 201},
		{"MG role at a resource group", testScope + "/resourceGroups/rg9", edgeRDName, "f0000000-0000-0000-0000-000000000003", 201},
		{"MG role at a resource", testScope + "/resourceGroups/rg9/providers/Microsoft.KeyVault/vaults/kv", edgeRDName,
			"f0000000-0000-0000-0000-000000000004", 201},
		{"RG role at its group", testScope + "/resourceGroups/rg1", rgRoleID, "f0000000-0000-0000-0000-000000000005", 201},
		{"RG role at another group", testScope + "/resourceGroups/rg2", rgRoleID, "f0000000-0000-0000-0000-000000000006", 400},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := edgeDo(t, ts, http.MethodPut, tc.scope+edgeAuth+"roleAssignments/"+tc.id+edgeAPI,
				raBody(tc.role, semPrincipalA))
			if got.status != tc.status {
				t.Fatalf("status %d, want %d (%s)", got.status, tc.status, got.body)
			}

			if tc.status == 400 && got.code != "RoleAssignmentScopeNotAssignableToRoleDefinition" {
				t.Fatalf("code %q", got.code)
			}
		})
	}
}

// TestLegacyDoubleSlashScopeSurvivesRestore restores a snapshot taken before
// scopes were canonicalized, holding an assignment and a custom role written
// through azurerm's "//subscriptions/..." path, and checks both stay
// addressable: GET, scoped list and DELETE find the assignment.
func TestLegacyDoubleSlashScopeSurvivesRestore(t *testing.T) {
	const legacyID = "dddddddd-0000-0000-0000-0000000000dd"

	legacy := `{"roleAssignments":{"` + legacyID + `":{"ID":"` + legacyID + `","RoleDefinitionID":"/providers/` +
		`Microsoft.Authorization/roleDefinitions/` + builtInReaderGUID + `","PrincipalID":"` + semPrincipalA + `",` +
		`"PrincipalType":"User","Scope":"//subscriptions/` + testSubscription + `/resourceGroups/rg1",` +
		`"CreatedOn":"2025-01-01T00:00:00Z","UpdatedOn":"2025-01-01T00:00:00Z"}}}`

	ts, drv := newEdgeServer(t)
	if err := drv.Restore(context.Background(), []byte(legacy)); err != nil {
		t.Fatal(err)
	}

	rgScope := testScope + "/resourceGroups/rg1"

	got := edgeDo(t, ts, http.MethodGet, rgScope+edgeAuth+"roleAssignments/"+legacyID+edgeAPI, "")
	if got.status != 200 || !strings.Contains(got.body, `"scope":"`+rgScope+`"`) {
		t.Fatalf("GET: %d %s", got.status, got.body)
	}

	list := edgeDo(t, ts, http.MethodGet, rgScope+edgeAuth+"roleAssignments"+edgeAPI+"&$filter=atScope()", "")
	if !strings.Contains(list.body, legacyID) {
		t.Fatalf("scoped list misses the legacy assignment: %s", list.body)
	}

	if del := edgeDo(t, ts, http.MethodDelete, rgScope+edgeAuth+"roleAssignments/"+legacyID+edgeAPI, ""); del.status != 200 {
		t.Fatalf("DELETE: %d %s", del.status, del.body)
	}

	if _, err := drv.GetRoleAssignment(context.Background(), legacyID); err == nil {
		t.Fatal("assignment still stored after DELETE")
	}
}

// TestHandlerPurgeResourceGroup drives the resource-group cascade hook.
func TestHandlerPurgeResourceGroup(t *testing.T) {
	drv := azureiam.New(config.NewOptions())
	h := iam.New(drv)
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)

	rgScope := testScope + "/resourceGroups/rg1"
	if got := edgeDo(t, ts, http.MethodPut, rgScope+edgeAuth+"roleAssignments/"+edgeRAName+edgeAPI,
		raBody(builtInReaderGUID, semPrincipalA)); got.status != 201 {
		t.Fatalf("create: %d %s", got.status, got.body)
	}

	if err := h.PurgeResourceGroup(context.Background(), testSubscription, "rg1"); err != nil {
		t.Fatal(err)
	}

	if got := edgeDo(t, ts, http.MethodGet, rgScope+edgeAuth+"roleAssignments/"+edgeRAName+edgeAPI, ""); got.status != 404 {
		t.Fatalf("after purge: %d", got.status)
	}
}

// TestRoleDefinitionStoredOutsideTheWire covers driver roles created through
// the portable IAM API rather than this handler: one with no ARM properties
// lists and assigns at any scope, one with an unreadable document is refused.
func TestRoleDefinitionStoredOutsideTheWire(t *testing.T) {
	ts, drv := newEdgeServer(t)
	ctx := context.Background()

	const (
		plainID  = "abababab-0000-0000-0000-000000000001"
		brokenID = "abababab-0000-0000-0000-000000000002"
	)

	if _, err := drv.CreateRole(ctx, driver.RoleConfig{Name: plainID}); err != nil {
		t.Fatal(err)
	}

	if _, err := drv.CreateRole(ctx, driver.RoleConfig{Name: brokenID, AssumeRolePolicyDoc: "not json"}); err != nil {
		t.Fatal(err)
	}

	rd := testScope + edgeAuth + "roleDefinitions/"

	if got := edgeDo(t, ts, http.MethodGet, rd+plainID+edgeAPI, ""); got.status != 200 {
		t.Fatalf("GET plain role: %d %s", got.status, got.body)
	}

	if got := edgeDo(t, ts, http.MethodPut, testScope+edgeAuth+"roleAssignments/"+edgeRAName+edgeAPI,
		raBody(plainID, semPrincipalA)); got.status != 201 {
		t.Fatalf("assign plain role: %d %s", got.status, got.body)
	}

	if got := edgeDo(t, ts, http.MethodGet, rd+brokenID+edgeAPI, ""); got.status != 500 {
		t.Fatalf("GET broken role: %d", got.status)
	}

	if got := edgeDo(t, ts, http.MethodDelete, rd+brokenID+edgeAPI, ""); got.status != 500 {
		t.Fatalf("DELETE broken role: %d", got.status)
	}

	got := edgeDo(t, ts, http.MethodPut, testScope+edgeAuth+"roleAssignments/e1e1e1e1-0000-0000-0000-000000000002"+edgeAPI,
		raBody(brokenID, semPrincipalA))
	if got.code != "RoleDefinitionDoesNotExist" {
		t.Fatalf("assign broken role: %d %q", got.status, got.code)
	}

	list := edgeDo(t, ts, http.MethodGet, testScope+edgeAuth+"roleDefinitions"+edgeAPI+"&$filter=type%20eq%20'CustomRole'", "")
	if strings.Contains(list.body, brokenID) {
		t.Fatal("unreadable role listed")
	}
}

func TestServeHTTPUnknownPaths(t *testing.T) {
	ts, _ := newEdgeServer(t)

	if got := edgeDo(t, ts, http.MethodGet, testScope+edgeAuth+"locks"+edgeAPI, ""); got.status != 404 {
		t.Fatalf("unknown kind: %d", got.status)
	}

	if got := edgeDo(t, ts, http.MethodGet, testScope+"/resourceGroups/rg"+edgeAPI, ""); got.code != "InvalidPath" {
		t.Fatalf("no authorization segment: %d %q", got.status, got.code)
	}
}
