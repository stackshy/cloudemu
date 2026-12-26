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
	"github.com/stackshy/cloudemu/v2/config"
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
	mvDiag      = "/providers/microsoft.insights/diagnosticSettings/ds1?api-version=2021-05-01-preview"
	// partnerDiagBody is a diagnostic setting with a destination the server
	// does not look up, so it needs no workspace or storage account.
	partnerDiagBody = `{"properties":{"marketplacePartnerId":"/subscriptions/s/resourceGroups/r/providers/Microsoft.Datadog/monitors/m"}}`
	mvLockAPI       = "?api-version=2016-09-01"
	mvEventSubs     = "/providers/Microsoft.EventGrid/eventSubscriptions"
	mvRoleAPI       = "?api-version=2022-04-01"
)

func rgPathIn(sub, rg string) string { return "/subscriptions/" + sub + "/resourceGroups/" + rg }

func acctPath(rg, name string) string { return rgPath(rg) + mvStorage + name }

func moveBody(target string, ids ...string) string {
	return `{"targetResourceGroup":"` + target + `","resources":["` + strings.Join(ids, `","`) + `"]}`
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e[mvErrorCode].(string)

	return code
}

// TestMoveResourcesReScopesStorageAccount moves a storage account into another
// group: validation moves nothing, the move answers 202, the account answers
// only under its new id, and deleting the source group leaves it alone.
func TestMoveResourcesReScopesStorageAccount(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("mvsrc"), mvLocation)
	c.mustPut(rgPath("mvdst"), mvLocation)

	acct := acctPath("mvsrc", "mvacct1")
	c.mustPut(acct, mvAcctBody)

	body := moveBody(rgPath("mvdst"), acct)

	if code, out := c.do(http.MethodPost, rgPath("mvsrc")+"/validateMoveResources", body); code != http.StatusAccepted {
		t.Fatalf("validateMoveResources: status %d (%v)", code, out)
	}

	c.wantStatus(http.MethodGet, acct, http.StatusOK)

	if code, out := c.do(http.MethodPost, rgPath("mvsrc")+"/moveResources", body); code != http.StatusAccepted {
		t.Fatalf("moveResources: status %d (%v)", code, out)
	}

	moved := acctPath("mvdst", "mvacct1")

	c.wantStatus(http.MethodGet, acct, http.StatusNotFound)

	code, got := c.do(http.MethodGet, moved, "")
	if code != http.StatusOK || got["id"] != moved {
		t.Fatalf("GET moved account: %d id=%v", code, got["id"])
	}

	c.do(http.MethodDelete, rgPath("mvsrc"), "")
	c.wantStatus(http.MethodGet, moved, http.StatusOK)
}

// TestMoveResourcesRejectsUserAssignedIdentity: Azure cannot move a
// user-assigned managed identity, so both actions answer
// ResourceMoveNotSupported, alone or listed with a movable account, and
// nothing moves.
func TestMoveResourcesRejectsUserAssignedIdentity(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("uisrc"), mvLocation)
	c.mustPut(rgPath("uidst"), mvLocation)

	idPath := rgPath("uisrc") + mvIdentity + "uid"
	c.mustPut(idPath, mvLocation)
	c.mustPut(idPath+mvFIC+"fic1", mvFICBody)

	acct := acctPath("uisrc", "uiacct1")
	c.mustPut(acct, mvAcctBody)

	for _, ids := range [][]string{{idPath}, {acct, idPath}} {
		for _, action := range []string{"/validateMoveResources", "/moveResources"} {
			code, out := c.do(http.MethodPost, rgPath("uisrc")+action, moveBody(rgPath("uidst"), ids...))
			if code != http.StatusConflict || errCode(out) != "ResourceMoveNotSupported" {
				t.Errorf("%s %v: %d %v, want 409 ResourceMoveNotSupported", action, ids, code, out)
			}
		}
	}

	c.wantStatus(http.MethodGet, idPath, http.StatusOK)
	c.wantStatus(http.MethodGet, idPath+mvFIC+"fic1", http.StatusOK)
	c.wantStatus(http.MethodGet, acct, http.StatusOK)
	c.wantStatus(http.MethodGet, rgPath("uidst")+mvIdentity+"uid", http.StatusNotFound)
}

// TestMoveResourcesAcrossSubscriptions moves an account into a group of
// another subscription.
func TestMoveResourcesAcrossSubscriptions(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("mvx"), mvLocation)
	c.mustPut(rgPathIn(mvOtherSub, "mvy"), mvLocation)

	acct := acctPath("mvx", "xacct1")
	c.mustPut(acct, mvAcctBody)

	if code, out := c.do(http.MethodPost, rgPath("mvx")+"/moveResources",
		moveBody(rgPathIn(mvOtherSub, "mvy"), acct)); code != http.StatusAccepted {
		t.Fatalf("moveResources: status %d (%v)", code, out)
	}

	c.wantStatus(http.MethodGet, acct, http.StatusNotFound)
	c.wantStatus(http.MethodGet, rgPathIn(mvOtherSub, "mvy")+mvStorage+"xacct1", http.StatusOK)
}

// TestMoveResourcesRejectsInvalidRequests pins the checks both endpoints run
// before anything moves.
func TestMoveResourcesRejectsInvalidRequests(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("mva"), mvLocation)
	c.mustPut(rgPath("mvb"), mvLocation)
	c.mustPut(rgPath("mvc"), mvLocation)

	acctA := acctPath("mva", "invacct1")
	c.mustPut(acctA, mvAcctBody)
	c.mustPut(acctPath("mvc", "invacct2"), mvAcctBody)
	c.mustPut(rgPath("mva")+mvVNet+"vn1", mvVNetBody)

	cases := []struct {
		name, group, body, code string
		status                  int
	}{
		{"missing source group", "nosuch", moveBody(rgPath("mvb"), acctA), "ResourceGroupNotFound", http.StatusNotFound},
		{"missing target group", "mva", moveBody(rgPath("nosuch"), acctA), "ResourceGroupNotFound", http.StatusNotFound},
		{"same group", "mva", moveBody(rgPath("mva"), acctA), "InvalidResourceMoveRequest", http.StatusBadRequest},
		{"no resources", "mva", `{"targetResourceGroup":"` + rgPath("mvb") + `","resources":[]}`,
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"malformed target", "mva", moveBody("mvb", acctA), "InvalidResourceMoveRequest", http.StatusBadRequest},
		{"resource in another group", "mva", moveBody(rgPath("mvb"), acctPath("mvc", "invacct2")),
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"child resource", "mva", moveBody(rgPath("mvb"), acctA+"/blobServices/default"),
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"listed twice", "mva", moveBody(rgPath("mvb"), acctA, strings.ToUpper(acctA[:1])+acctA[1:]),
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"listed twice with a trailing slash", "mva", moveBody(rgPath("mvb"), acctA, acctA+"/"),
			"InvalidResourceMoveRequest", http.StatusBadRequest},
		{"missing resource", "mva", moveBody(rgPath("mvb"), acctPath("mva", "ghostacct")),
			"ResourceNotFound", http.StatusNotFound},
		{"unsupported type", "mva", moveBody(rgPath("mvc"), rgPath("mva")+mvVNet+"vn1"),
			"ResourceMoveNotSupported", http.StatusConflict},
		{"unsupported type listed with a movable one", "mva", moveBody(rgPath("mvc"), acctA, rgPath("mva")+mvVNet+"vn1"),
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
	c.wantStatus(http.MethodGet, acctA, http.StatusOK)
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

	acct := acctPath("stsrc", "mvdata1")
	c.mustPut(acct, mvAcctBody)
	c.mustPut(acct+"/blobServices/default/containers/ctr1", `{}`)

	_, keysBefore := c.do(http.MethodPost, acct+"/listKeys", "")

	if code, out := c.do(http.MethodPost, rgPath("stsrc")+"/moveResources", moveBody(rgPath("stdst"), acct)); code != http.StatusAccepted {
		t.Fatalf("moveResources: status %d (%v)", code, out)
	}

	moved := acctPath("stdst", "mvdata1")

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
// listing follows the move, the moved account takes the target group's own
// spelling, and a second move brings it back.
func TestMoveResourcesUpdatesGroupListingAndMovesBack(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("lsa"), mvLocation)
	c.mustPut(rgPath("lsb"), mvLocation)

	acct := acctPath("lsa", "roundtrip1")
	c.mustPut(acct, mvAcctBody)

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

	if code, out := c.do(http.MethodPost, rgPath("lsa")+"/moveResources", moveBody(rgPath("LSB"), acct)); code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	if names("lsa") != "" || names("lsb") != "roundtrip1" {
		t.Errorf("after move: lsa=[%s] lsb=[%s]", names("lsa"), names("lsb"))
	}

	back := acctPath("lsb", "roundtrip1")
	if _, got := c.do(http.MethodGet, back, ""); got["id"] != back {
		t.Errorf("moved id = %v, want the group's own casing", got["id"])
	}

	if code, out := c.do(http.MethodPost, rgPath("lsb")+"/moveResources", moveBody(rgPath("lsa"), back)); code != http.StatusAccepted {
		t.Fatalf("move back: %d %v", code, out)
	}

	c.wantStatus(http.MethodGet, acct, http.StatusOK)
	c.wantStatus(http.MethodGet, back, http.StatusNotFound)
}

// TestMoveResourcesHonorsReadOnlyLocks: a read-only lock on the source or
// target group blocks the move; a lock on the resource itself does not, and
// the resource's locks move with it.
func TestMoveResourcesHonorsReadOnlyLocks(t *testing.T) {
	c := newCasClient(t)

	for _, rg := range []string{"lksrc", "lkdst"} {
		c.mustPut(rgPath(rg), mvLocation)
	}

	acct := acctPath("lksrc", "lockedacct")
	c.mustPut(acct, mvAcctBody)

	lock := func(scope, name, level string) string {
		p := scope + "/providers/Microsoft.Authorization/locks/" + name + mvLockAPI
		c.mustPut(p, `{"properties":{"level":"`+level+`"}}`)

		return p
	}

	for _, tc := range []struct{ name, scope string }{
		{"source group", rgPath("lksrc")},
		{"target group", rgPath("lkdst")},
	} {
		lp := lock(tc.scope, "ro", "ReadOnly")

		for _, action := range []string{"/validateMoveResources", "/moveResources"} {
			code, out := c.do(http.MethodPost, rgPath("lksrc")+action, moveBody(rgPath("lkdst"), acct))
			if code != http.StatusConflict || errCode(out) != "ScopeLocked" {
				t.Errorf("read-only lock on %s %s: %d %v, want 409 ScopeLocked", tc.name, action, code, out)
			}
		}

		c.do(http.MethodDelete, lp, "")
	}

	c.wantStatus(http.MethodGet, acct, http.StatusOK)

	oldLock := lock(acct, "nodelete", "CanNotDelete")

	if code, out := c.do(http.MethodPost, rgPath("lksrc")+"/moveResources", moveBody(rgPath("lkdst"), acct)); code != http.StatusAccepted {
		t.Fatalf("move of a locked resource: %d %v", code, out)
	}

	moved := acctPath("lkdst", "lockedacct")

	// The lock moved with the account: it lists at the new id, still protects
	// the account there, and is gone from the old id.
	c.wantStatus(http.MethodGet, moved+"/providers/Microsoft.Authorization/locks/nodelete"+mvLockAPI, http.StatusOK)
	c.wantStatus(http.MethodDelete, moved, http.StatusConflict)
	c.wantStatus(http.MethodGet, oldLock, http.StatusNotFound)
}

// TestMoveResourcesMovesDiagnosticSettings: a diagnostic setting on a moved
// resource answers at the new id and no longer at the old one.
func TestMoveResourcesMovesDiagnosticSettings(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("dgsrc"), mvLocation)
	c.mustPut(rgPath("dgdst"), mvLocation)

	acct := acctPath("dgsrc", "diagacct")
	c.mustPut(acct, mvAcctBody)
	c.mustPut(acct+mvDiag, partnerDiagBody)

	if code, out := c.do(http.MethodPost, rgPath("dgsrc")+"/moveResources", moveBody(rgPath("dgdst"), acct)); code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	c.wantStatus(http.MethodGet, acctPath("dgdst", "diagacct")+mvDiag, http.StatusOK)
	c.wantStatus(http.MethodGet, acct+mvDiag, http.StatusNotFound)
}

// TestMoveResourcesMovesEventSubscriptions: an Event Grid event subscription
// scoped on a moved account moves with it, across subscriptions too. It
// answers and lists at the new id, reports the new scope as its topic, is gone
// from the old id, and a new account at the old id does not inherit it.
// Subscriptions on the source group and on an account that stays do not move.
func TestMoveResourcesMovesEventSubscriptions(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("egsrc"), mvLocation)
	c.mustPut(rgPathIn(mvOtherSub, "egdst"), mvLocation)

	acct := acctPath("egsrc", "egacct1")
	stay := acctPath("egsrc", "egacct2")
	c.mustPut(acct, mvAcctBody)
	c.mustPut(stay, mvAcctBody)

	const subBody = `{"properties":{"destination":{"endpointType":"WebHook",` +
		`"properties":{"endpointUrl":"https://example.com/hook"}}}}`

	c.mustPut(acct+mvEventSubs+"/es1", subBody)
	c.mustPut(stay+mvEventSubs+"/es2", subBody)
	c.mustPut(rgPath("egsrc")+mvEventSubs+"/esrg", subBody)

	if code, out := c.do(http.MethodPost, rgPath("egsrc")+"/moveResources",
		moveBody(rgPathIn(mvOtherSub, "egdst"), acct)); code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	moved := rgPathIn(mvOtherSub, "egdst") + mvStorage + "egacct1"

	code, got := c.do(http.MethodGet, moved+mvEventSubs+"/es1", "")
	props, _ := got["properties"].(map[string]any)

	if code != http.StatusOK || got["id"] != moved+mvEventSubs+"/es1" || props["topic"] != moved {
		t.Errorf("GET moved subscription: %d id=%v topic=%v", code, got["id"], props["topic"])
	}

	if code, out := c.do(http.MethodGet, moved+mvEventSubs, ""); code != http.StatusOK || listLen(out) != 1 {
		t.Errorf("list at the new id: %d %v, want one subscription", code, out)
	}

	c.wantStatus(http.MethodGet, acct+mvEventSubs+"/es1", http.StatusNotFound)
	c.wantStatus(http.MethodGet, stay+mvEventSubs+"/es2", http.StatusOK)
	c.wantStatus(http.MethodGet, rgPath("egsrc")+mvEventSubs+"/esrg", http.StatusOK)

	// A new account under the old id starts without the moved subscription.
	c.mustPut(acctPath("egsrc", "egacct3"), mvAcctBody)

	if code, out := c.do(http.MethodGet, acct+mvEventSubs, ""); code != http.StatusOK || listLen(out) != 0 {
		t.Errorf("list at the old id: %d %v, want none", code, out)
	}

	// Deleting the source group leaves the moved subscription alone.
	c.do(http.MethodDelete, rgPath("egsrc"), "")
	c.wantStatus(http.MethodGet, moved+mvEventSubs+"/es1", http.StatusOK)
}

func listLen(out map[string]any) int {
	v, _ := out["value"].([]any)

	return len(v)
}

// TestMoveResourcesReKeysByTheResourcesOwnSpelling: the request spells the
// keywords, subscription, group, provider and account name in other casings,
// with a trailing slash; everything kept by the account's id answers at its
// canonical new id, and role assignments on it are removed, as Azure removes
// orphaned ones.
func TestMoveResourcesReKeysByTheResourcesOwnSpelling(t *testing.T) {
	c := newCasClient(t)
	c.mustPut(rgPath("cssrc"), mvLocation)
	c.mustPut(rgPath("csdst"), mvLocation)

	const raGUID = "6f0c2b1e-4d3a-4f6b-9c2e-8a7d5e1b3c90"

	acct := acctPath("cssrc", "caseacct")
	ra := acct + "/providers/Microsoft.Authorization/roleAssignments/" + raGUID
	lock := "/providers/Microsoft.Authorization/locks/keep" + mvLockAPI

	c.mustPut(acct, `{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"},"properties":{"madeUpProp":"kept"}}`)
	c.mustPut(acct+mvDiag, partnerDiagBody)
	c.mustPut(acct+lock, `{"properties":{"level":"CanNotDelete"}}`)
	c.mustPut(ra, `{"properties":{"roleDefinitionId":"/subscriptions/`+casSub+
		`/providers/Microsoft.Authorization/roleDefinitions/acdd72a7-3385-48ef-bd42-f606fba81ae7",`+
		`"principalId":"00000000-0000-0000-0000-0000000000aa"}}`)
	c.wantStatus(http.MethodGet, ra+mvRoleAPI, http.StatusOK)

	requestID := "/SUBSCRIPTIONS/" + strings.ToUpper(casSub) +
		"/ResourceGroups/CSSRC/Providers/microsoft.storage/storageaccounts/CASEACCT/"
	target := "/subscriptions/" + strings.ToUpper(casSub) + "/resourceGroups/CSDST"

	code, out := c.do(http.MethodPost, rgPath("cssrc")+"/moveResources", moveBody(target, requestID))
	if code != http.StatusAccepted {
		t.Fatalf("move: %d %v", code, out)
	}

	moved := acctPath("csdst", "caseacct")

	code, got := c.do(http.MethodGet, moved, "")
	props, _ := got["properties"].(map[string]any)

	if code != http.StatusOK || got["id"] != moved || props["madeUpProp"] != "kept" {
		t.Errorf("GET moved account: %d id=%v madeUpProp=%v", code, got["id"], props["madeUpProp"])
	}

	c.wantStatus(http.MethodGet, moved+mvDiag, http.StatusOK)
	c.wantStatus(http.MethodGet, moved+lock, http.StatusOK)
	c.wantStatus(http.MethodDelete, moved, http.StatusConflict)
	c.wantStatus(http.MethodGet, ra+mvRoleAPI, http.StatusNotFound)
	c.wantStatus(http.MethodGet, moved+"/providers/Microsoft.Authorization/roleAssignments/"+raGUID+mvRoleAPI,
		http.StatusNotFound)
}

// TestMoveResourcesSDK drives both actions through the real armresources
// client, proving the 202 + Location answer satisfies its poller.
func TestMoveResourcesSDK(t *testing.T) {
	ctx := context.Background()
	ts := httptest.NewTLSServer(azureserver.NewFromProvider(cloudemu.NewAzure(config.WithAzureSubscriptions(casSub, mvOtherSub))))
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
	acct := acctPath("sdksrc", "sdkacct1")
	c.mustPut(acct, mvAcctBody)

	client, err := armresources.NewClient(casSub, moveCred{}, opts)
	if err != nil {
		t.Fatal(err)
	}

	poll := &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}
	info := armresources.MoveInfo{
		Resources:           []*string{to.Ptr(acct)},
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

	c.wantStatus(http.MethodGet, acctPath("sdkdst", "sdkacct1"), http.StatusOK)

	// A rejected request surfaces as an error from Begin, with the ARM code.
	_, err = client.BeginMoveResources(ctx, "sdksrc", armresources.MoveInfo{
		Resources:           []*string{to.Ptr(acctPath("sdksrc", "ghostacct"))},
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
