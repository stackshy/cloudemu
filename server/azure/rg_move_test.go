package azure_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

const (
	mvLocation = `{"location":"eastus"}`
	mvIdentity = "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/"
	mvStorage  = "/providers/Microsoft.Storage/storageAccounts/"
	mvVNet     = "/providers/Microsoft.Network/virtualNetworks/"
	mvFIC      = "/federatedIdentityCredentials/"
	mvOtherSub = "sub-move-target"
	mvFICBody  = `{"properties":{"issuer":"https://issuer.example","subject":"system:serviceaccount:ns:sa",` +
		`"audiences":["api://AzureADTokenExchange"]}}`
	mvAcctBody  = `{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"}}`
	mvVNetBody  = `{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`
	mvErrorCode = "code"
)

func rgPathIn(sub, rg string) string { return "/subscriptions/" + sub + "/resourceGroups/" + rg }

func moveBody(target string, ids ...string) string {
	return `{"targetResourceGroup":"` + target + `","resources":["` + strings.Join(ids, `","`) + `"]}`
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e[mvErrorCode].(string)

	return code
}

// TestMoveResourcesReScopesIdentityAndStorageAccount moves a user-assigned
// identity (with a federated credential) and a storage account into another
// group: both answer under their new id, keep their minted ids, and are gone
// from the source group.
func TestMoveResourcesReScopesIdentityAndStorageAccount(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("mvsrc"), mvLocation)
	c.mustPut(rgPath("mvdst"), mvLocation)

	idPath := rgPath("mvsrc") + mvIdentity + "mvid"
	acctPath := rgPath("mvsrc") + mvStorage + "mvacct1"

	c.mustPut(idPath, mvLocation)
	c.mustPut(idPath+mvFIC+"fic1", mvFICBody)
	c.mustPut(acctPath, mvAcctBody)

	_, before := c.do(http.MethodGet, idPath, "")
	beforeProps, _ := before["properties"].(map[string]any)

	body := moveBody(rgPath("mvdst"), idPath, acctPath)

	// Validation answers 202 and moves nothing.
	if code, out := c.do(http.MethodPost, rgPath("mvsrc")+"/validateMoveResources", body); code != http.StatusAccepted {
		t.Fatalf("validateMoveResources: status %d (%v)", code, out)
	}

	c.wantStatus(http.MethodGet, idPath, http.StatusOK)

	if code, out := c.do(http.MethodPost, rgPath("mvsrc")+"/moveResources", body); code != http.StatusAccepted {
		t.Fatalf("moveResources: status %d (%v)", code, out)
	}

	newID := rgPath("mvdst") + mvIdentity + "mvid"

	c.wantStatus(http.MethodGet, idPath, http.StatusNotFound)
	c.wantStatus(http.MethodGet, idPath+mvFIC+"fic1", http.StatusNotFound)
	c.wantStatus(http.MethodGet, acctPath, http.StatusNotFound)
	c.wantStatus(http.MethodGet, newID+mvFIC+"fic1", http.StatusOK)

	code, after := c.do(http.MethodGet, newID, "")
	if code != http.StatusOK {
		t.Fatalf("GET moved identity: status %d (%v)", code, after)
	}

	if got, _ := after["id"].(string); !strings.EqualFold(got, newID) {
		t.Errorf("moved identity id = %q, want %q", got, newID)
	}

	afterProps, _ := after["properties"].(map[string]any)
	if afterProps["principalId"] != beforeProps["principalId"] || afterProps["clientId"] != beforeProps["clientId"] {
		t.Errorf("move changed the minted ids: before %v, after %v", beforeProps, afterProps)
	}

	code, acct := c.do(http.MethodGet, rgPath("mvdst")+mvStorage+"mvacct1", "")
	if code != http.StatusOK {
		t.Fatalf("GET moved storage account: status %d (%v)", code, acct)
	}

	if got, _ := acct["id"].(string); !strings.EqualFold(got, rgPath("mvdst")+mvStorage+"mvacct1") {
		t.Errorf("moved storage account id = %q", got)
	}

	// Deleting the source group no longer touches the moved resources.
	c.do(http.MethodDelete, rgPath("mvsrc"), "")
	c.wantStatus(http.MethodGet, newID, http.StatusOK)
	c.wantStatus(http.MethodGet, rgPath("mvdst")+mvStorage+"mvacct1", http.StatusOK)
}

// TestMoveResourcesAcrossSubscriptions moves an identity into a group of
// another subscription.
func TestMoveResourcesAcrossSubscriptions(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("mvx"), mvLocation)
	c.mustPut(rgPathIn(mvOtherSub, "mvy"), mvLocation)

	idPath := rgPath("mvx") + mvIdentity + "xid"
	c.mustPut(idPath, mvLocation)

	if code, out := c.do(http.MethodPost, rgPath("mvx")+"/moveResources",
		moveBody(rgPathIn(mvOtherSub, "mvy"), idPath)); code != http.StatusAccepted {
		t.Fatalf("moveResources: status %d (%v)", code, out)
	}

	c.wantStatus(http.MethodGet, idPath, http.StatusNotFound)
	c.wantStatus(http.MethodGet, rgPathIn(mvOtherSub, "mvy")+mvIdentity+"xid", http.StatusOK)
}

// TestMoveResourcesRejectsInvalidRequests pins the checks both endpoints run
// before anything moves.
func TestMoveResourcesRejectsInvalidRequests(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("mva"), mvLocation)
	c.mustPut(rgPath("mvb"), mvLocation)
	c.mustPut(rgPath("mvc"), mvLocation)

	idA := rgPath("mva") + mvIdentity + "dup"
	c.mustPut(idA, mvLocation)
	c.mustPut(rgPath("mvb")+mvIdentity+"dup", mvLocation)
	c.mustPut(rgPath("mvc")+mvIdentity+"elsewhere", mvLocation)
	c.mustPut(rgPath("mva")+mvVNet+"vn1", mvVNetBody)

	cases := []struct {
		name, group, body, code string
		status                  int
	}{
		{"missing source group", "nosuch", moveBody(rgPath("mvb"), idA), "ResourceGroupNotFound", http.StatusNotFound},
		{"missing target group", "mva", moveBody(rgPath("nosuch"), idA), "ResourceGroupNotFound", http.StatusNotFound},
		{"same group", "mva", moveBody(rgPath("mva"), idA), "InvalidResourceMoveRequest", http.StatusBadRequest},
		{"no resources", "mva", `{"targetResourceGroup":"` + rgPath("mvb") + `","resources":[]}`,
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"malformed target", "mva", moveBody("mvb", idA), "InvalidResourceMoveRequest", http.StatusBadRequest},
		{"resource in another group", "mva", moveBody(rgPath("mvb"), rgPath("mvc")+mvIdentity+"elsewhere"),
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"child resource", "mva", moveBody(rgPath("mvb"), idA+mvFIC+"f"), "InvalidResourceMoveRequest", http.StatusBadRequest},
		{"listed twice", "mva", moveBody(rgPath("mvb"), idA, strings.ToUpper(idA[:1])+idA[1:]),
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"missing resource", "mva", moveBody(rgPath("mvb"), rgPath("mva")+mvIdentity+"ghost"),
			"ResourceNotFound", http.StatusNotFound},
		{"name taken in target", "mva", moveBody(rgPath("mvb"), idA),
			"ResourceMoveProviderValidationFailed", http.StatusConflict},
		{"unsupported type", "mva", moveBody(rgPath("mvc"), rgPath("mva")+mvVNet+"vn1"),
			"ResourceMoveNotSupported", http.StatusConflict},
	}

	for _, tc := range cases {
		for _, action := range []string{"/validateMoveResources", "/moveResources"} {
			code, out := c.do(http.MethodPost, rgPath(tc.group)+action, tc.body)
			if code != tc.status || errCode(out) != tc.code {
				t.Errorf("%s %s: status %d code %q, want %d %q (%v)", tc.name, action, code, errCode(out),
					tc.status, tc.code, out)
			}
		}
	}

	// Nothing moved, so the rejected requests left every resource in place.
	c.wantStatus(http.MethodGet, idA, http.StatusOK)
	c.wantStatus(http.MethodGet, rgPath("mva")+mvVNet+"vn1", http.StatusOK)
	c.wantStatus(http.MethodGet, rgPath("mva")+"/moveResources", http.StatusMethodNotAllowed)
}

// TestMoveResourcesStorageAccountKeepsItsData: a moved account keeps its
// containers and access keys, answers under the new group's listings and
// leaves the old group's.
func TestMoveResourcesStorageAccountKeepsItsData(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("stsrc"), mvLocation)
	c.mustPut(rgPath("stdst"), mvLocation)

	acct := rgPath("stsrc") + mvStorage + "mvdata1"
	c.mustPut(acct, mvAcctBody)
	c.mustPut(acct+"/blobServices/default/containers/ctr1", `{}`)

	_, keysBefore := c.do(http.MethodPost, acct+"/listKeys", "")

	if code, out := c.do(http.MethodPost, rgPath("stsrc")+"/moveResources", moveBody(rgPath("stdst"), acct)); code != http.StatusAccepted {
		t.Fatalf("moveResources: status %d (%v)", code, out)
	}

	moved := rgPath("stdst") + mvStorage + "mvdata1"

	c.wantStatus(http.MethodGet, moved+"/blobServices/default/containers/ctr1", http.StatusOK)

	code, keysAfter := c.do(http.MethodPost, moved+"/listKeys", "")
	if code != http.StatusOK || !reflect.DeepEqual(keysAfter, keysBefore) {
		t.Errorf("listKeys after move: %d %v, want %v", code, keysAfter, keysBefore)
	}

	listed := func(rg string) bool {
		_, out := c.do(http.MethodGet, rgPath(rg)+"/providers/Microsoft.Storage/storageAccounts", "")
		vals, _ := out["value"].([]any)

		for _, v := range vals {
			if m, _ := v.(map[string]any); m["name"] == "mvdata1" {
				return true
			}
		}

		return false
	}

	if listed("stsrc") || !listed("stdst") {
		t.Errorf("account listed in source=%v target=%v, want false/true", listed("stsrc"), listed("stdst"))
	}
}

// TestMoveResourcesUpdatesGroupListingAndMovesBack: the generic resources
// listing follows the move, and a second move brings the resource back.
func TestMoveResourcesUpdatesGroupListingAndMovesBack(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("lsa"), mvLocation)
	c.mustPut(rgPath("lsb"), mvLocation)

	idPath := rgPath("lsa") + mvIdentity + "roundtrip"
	c.mustPut(idPath, mvLocation)

	names := func(rg string) string {
		_, out := c.do(http.MethodGet, rgPath(rg)+"/resources", "")
		vals, _ := out["value"].([]any)

		var got []string

		for _, v := range vals {
			m, _ := v.(map[string]any)
			n, _ := m["name"].(string)
			got = append(got, n)
		}

		return strings.Join(got, ",")
	}

	// The request spells the target in another casing; the moved resource
	// takes the group's own spelling.
	if code, out := c.do(http.MethodPost, rgPath("lsa")+"/moveResources", moveBody(rgPath("LSB"), idPath)); code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	if names("lsa") != "" || names("lsb") != "roundtrip" {
		t.Errorf("after move: lsa=[%s] lsb=[%s]", names("lsa"), names("lsb"))
	}

	if _, got := c.do(http.MethodGet, rgPath("lsb")+mvIdentity+"roundtrip", ""); got["id"] != rgPath("lsb")+mvIdentity+"roundtrip" {
		t.Errorf("moved id = %v, want the group's own casing", got["id"])
	}

	back := rgPath("lsb") + mvIdentity + "roundtrip"
	if code, out := c.do(http.MethodPost, rgPath("lsb")+"/moveResources", moveBody(rgPath("lsa"), back)); code != http.StatusAccepted {
		t.Fatalf("move back: %d %v", code, out)
	}

	c.wantStatus(http.MethodGet, idPath, http.StatusOK)
	c.wantStatus(http.MethodGet, back, http.StatusNotFound)
}

// TestMoveResourcesHonorsReadOnlyLocks: a read-only lock on the source or
// target group blocks the move; a read-only lock on the resource itself does
// not, and the resource's locks move with it.
func TestMoveResourcesHonorsReadOnlyLocks(t *testing.T) {
	c := newCasClient(t)

	for _, rg := range []string{"lksrc", "lkdst"} {
		c.mustPut(rgPath(rg), mvLocation)
	}

	idPath := rgPath("lksrc") + mvIdentity + "locked"
	c.mustPut(idPath, mvLocation)

	const lockAPI = "?api-version=2016-09-01"

	lock := func(scope, name, level string) string {
		p := scope + "/providers/Microsoft.Authorization/locks/" + name + lockAPI
		c.mustPut(p, `{"properties":{"level":"`+level+`"}}`)

		return p
	}

	for _, tc := range []struct{ name, scope string }{
		{"source group", rgPath("lksrc")},
		{"target group", rgPath("lkdst")},
	} {
		lp := lock(tc.scope, "ro", "ReadOnly")

		for _, action := range []string{"/validateMoveResources", "/moveResources"} {
			code, out := c.do(http.MethodPost, rgPath("lksrc")+action, moveBody(rgPath("lkdst"), idPath))
			if code != http.StatusConflict || errCode(out) != "ScopeLocked" {
				t.Errorf("read-only lock on %s %s: %d %v, want 409 ScopeLocked", tc.name, action, code, out)
			}
		}

		c.do(http.MethodDelete, lp, "")
	}

	c.wantStatus(http.MethodGet, idPath, http.StatusOK)

	lock(idPath, "nodelete", "CanNotDelete")

	if code, out := c.do(http.MethodPost, rgPath("lksrc")+"/moveResources", moveBody(rgPath("lkdst"), idPath)); code != http.StatusAccepted {
		t.Fatalf("move of a locked resource: %d %v", code, out)
	}

	moved := rgPath("lkdst") + mvIdentity + "locked"

	// The lock moved with the identity: it still protects it at the new id,
	// lists there, and no longer covers the old id.
	c.wantStatus(http.MethodDelete, moved, http.StatusConflict)
	c.wantStatus(http.MethodGet, moved+"/providers/Microsoft.Authorization/locks/nodelete"+lockAPI, http.StatusOK)

	c.mustPut(idPath, mvLocation)
	c.wantStatus(http.MethodDelete, idPath, http.StatusOK)
}

// TestMoveResourcesMovesDiagnosticSettings: a diagnostic setting on a moved
// resource answers at the new id, and a new resource at the old id does not
// inherit it.
func TestMoveResourcesMovesDiagnosticSettings(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("dgsrc"), mvLocation)
	c.mustPut(rgPath("dgdst"), mvLocation)

	const diag = "/providers/microsoft.insights/diagnosticSettings/ds1?api-version=2021-05-01-preview"

	idPath := rgPath("dgsrc") + mvIdentity + "diag"
	c.mustPut(idPath, mvLocation)
	c.mustPut(idPath+diag, `{"properties":{"logs":[]}}`)

	if code, out := c.do(http.MethodPost, rgPath("dgsrc")+"/moveResources", moveBody(rgPath("dgdst"), idPath)); code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	c.wantStatus(http.MethodGet, rgPath("dgdst")+mvIdentity+"diag"+diag, http.StatusOK)

	c.mustPut(idPath, mvLocation)
	c.wantStatus(http.MethodGet, idPath+diag, http.StatusNotFound)
}

// TestMoveResourcesReKeysByTheResourcesOwnSpelling: the request spells the
// resource and the target group in other casings; everything kept by the
// resource's id answers at its canonical new id, and role assignments on it
// are removed, as Azure removes orphaned ones.
func TestMoveResourcesReKeysByTheResourcesOwnSpelling(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("cssrc"), mvLocation)
	c.mustPut(rgPath("csdst"), mvLocation)

	const (
		diag   = "/providers/microsoft.insights/diagnosticSettings/ds1?api-version=2021-05-01-preview"
		lock   = "/providers/Microsoft.Authorization/locks/keep?api-version=2016-09-01"
		raGUID = "11111111-2222-3333-4444-555555555555"
	)

	idPath := rgPath("cssrc") + mvIdentity + "casey"
	ra := idPath + "/providers/Microsoft.Authorization/roleAssignments/" + raGUID

	c.mustPut(idPath, `{"location":"eastus","properties":{"madeUpProp":"kept"}}`)
	c.mustPut(idPath+diag, `{"properties":{"logs":[]}}`)
	c.mustPut(idPath+lock, `{"properties":{"level":"CanNotDelete"}}`)
	c.mustPut(ra, `{"properties":{"roleDefinitionId":"/subscriptions/`+casSub+
		`/providers/Microsoft.Authorization/roleDefinitions/acdd72a7-3385-48ef-bd42-f606fba81ae7",`+
		`"principalId":"00000000-0000-0000-0000-0000000000aa"}}`)

	c.wantStatus(http.MethodGet, ra+"?api-version=2022-04-01", http.StatusOK)

	// Keywords, subscription, provider and name all spelled differently, with
	// a trailing slash.
	requestID := "/SUBSCRIPTIONS/" + strings.ToUpper(casSub) +
		"/ResourceGroups/cssrc/Providers/microsoft.managedidentity/userAssignedIdentities/CASEY/"
	target := "/subscriptions/" + strings.ToUpper(casSub) + "/resourceGroups/CSDST"
	code, out := c.do(http.MethodPost, rgPath("cssrc")+"/moveResources", moveBody(target, requestID))
	if code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	moved := rgPath("csdst") + mvIdentity + "casey"

	code, got := c.do(http.MethodGet, moved, "")
	props, _ := got["properties"].(map[string]any)

	if code != http.StatusOK || got["id"] != moved || props["madeUpProp"] != "kept" {
		t.Errorf("GET moved identity: %d id=%v madeUpProp=%v", code, got["id"], props["madeUpProp"])
	}

	c.wantStatus(http.MethodGet, moved+diag, http.StatusOK)
	c.wantStatus(http.MethodGet, moved+lock, http.StatusOK)
	c.wantStatus(http.MethodDelete, moved, http.StatusConflict)
	c.wantStatus(http.MethodGet, ra+"?api-version=2022-04-01", http.StatusNotFound)
	c.wantStatus(http.MethodGet, moved+"/providers/Microsoft.Authorization/roleAssignments/"+raGUID+"?api-version=2022-04-01",
		http.StatusNotFound)
}

// TestMoveResourcesKeepsUnmodeledProperties: properties the emulator does not
// model but echoes back follow the resource to its new id.
func TestMoveResourcesKeepsUnmodeledProperties(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("upsrc"), mvLocation)
	c.mustPut(rgPath("updst"), mvLocation)

	idPath := rgPath("upsrc") + mvIdentity + "props"
	c.mustPut(idPath, `{"location":"eastus","properties":{"madeUpProp":"kept"}}`)

	propOf := func(path string) any {
		_, out := c.do(http.MethodGet, path, "")
		props, _ := out["properties"].(map[string]any)

		return props["madeUpProp"]
	}

	if got := propOf(idPath); got != "kept" {
		t.Fatalf("before move: madeUpProp = %v, want kept", got)
	}

	if code, out := c.do(http.MethodPost, rgPath("upsrc")+"/moveResources", moveBody(rgPath("updst"), idPath)); code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	if got := propOf(rgPath("updst") + mvIdentity + "props"); got != "kept" {
		t.Errorf("after move: madeUpProp = %v, want kept", got)
	}

	// A new identity at the old id does not inherit the moved one's properties.
	c.mustPut(idPath, mvLocation)

	if got := propOf(idPath); got != nil {
		t.Errorf("new identity at the old id: madeUpProp = %v, want none", got)
	}
}

// TestMoveResourcesSDK drives both actions through the real armresources
// client, proving the 202 + Location answer satisfies its poller.
func TestMoveResourcesSDK(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure()))
	t.Cleanup(ts.Close)

	opts := &arm.ClientOptions{ClientOptions: azcore.ClientOptions{
		Cloud: cloud.Configuration{Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
			cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
		}},
		Transport: ts.Client(),
		Retry:     policy.RetryOptions{MaxRetries: -1},
	}}

	groups, err := armresources.NewResourceGroupsClient(casSub, moveCred{}, opts)
	if err != nil {
		t.Fatal(err)
	}

	for _, rg := range []string{"sdksrc", "sdkdst"} {
		if _, err := groups.CreateOrUpdate(ctx, rg, armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
			t.Fatalf("create %s: %v", rg, err)
		}
	}

	c := &casClient{t: t, ts: ts}
	idPath := rgPath("sdksrc") + mvIdentity + "sdkid"
	c.mustPut(idPath, mvLocation)

	client, err := armresources.NewClient(casSub, moveCred{}, opts)
	if err != nil {
		t.Fatal(err)
	}

	poll := &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}
	info := armresources.MoveInfo{
		Resources:           []*string{to.Ptr(idPath)},
		TargetResourceGroup: to.Ptr(rgPath("sdkdst")),
	}

	validate, err := client.BeginValidateMoveResources(ctx, "sdksrc", info, nil)
	if err != nil {
		t.Fatalf("BeginValidateMoveResources: %v", err)
	}

	if _, err := validate.PollUntilDone(ctx, poll); err != nil {
		t.Fatalf("validate poll: %v", err)
	}

	move, err := client.BeginMoveResources(ctx, "sdksrc", info, nil)
	if err != nil {
		t.Fatalf("BeginMoveResources: %v", err)
	}

	if _, err := move.PollUntilDone(ctx, poll); err != nil {
		t.Fatalf("move poll: %v", err)
	}

	c.wantStatus(http.MethodGet, rgPath("sdkdst")+mvIdentity+"sdkid", http.StatusOK)

	// A rejected request surfaces as an error from Begin, with the ARM code.
	_, err = client.BeginMoveResources(ctx, "sdksrc", armresources.MoveInfo{
		Resources:           []*string{to.Ptr(rgPath("sdksrc") + mvIdentity + "ghost")},
		TargetResourceGroup: to.Ptr(rgPath("sdkdst")),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "ResourceNotFound") {
		t.Errorf("move of a missing resource: err = %v, want ResourceNotFound", err)
	}
}

type moveCred struct{}

func (moveCred) GetToken(_ context.Context, _ policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}
