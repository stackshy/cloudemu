package iam_test

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
	iamv1 "google.golang.org/api/iam/v1"
)

// createSA is a small helper: creates an SA and returns its email.
func createSA(t *testing.T, svc *iamv1.Service, accountID string) string {
	t.Helper()

	parent := "projects/" + testProject

	sa, err := svc.Projects.ServiceAccounts.Create(parent, &iamv1.CreateServiceAccountRequest{
		AccountId: accountID,
	}).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("Create %s: %v", accountID, err)
	}

	return sa.Email
}

// TestSDKGCPIAMTestIamPermissions guards the HIGH finding: TestIamPermissions
// on an SA must return the held subset of requested permissions, not 404.
func TestSDKGCPIAMTestIamPermissions(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	email := createSA(t, svc, "perm-sa")
	resource := "projects/" + testProject + "/serviceAccounts/" + email

	resp, err := svc.Projects.ServiceAccounts.TestIamPermissions(resource,
		&iamv1.TestIamPermissionsRequest{
			Permissions: []string{"iam.serviceAccounts.actAs", "iam.serviceAccounts.get"},
		}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("TestIamPermissions: %v", err)
	}

	// With no restricting policy the resource owner holds every requested perm.
	if len(resp.Permissions) != 2 {
		t.Fatalf("got %d held permissions, want 2: %v", len(resp.Permissions), resp.Permissions)
	}
}

// TestSDKGCPIAMTestIamPermissionsSubset checks that a bound custom role narrows
// the held set to exactly that role's includedPermissions.
func TestSDKGCPIAMTestIamPermissionsSubset(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	parent := "projects/" + testProject

	if _, err := svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
		RoleId: "actAsOnly",
		Role: &iamv1.Role{
			Title:               "Act As Only",
			IncludedPermissions: []string{"iam.serviceAccounts.actAs"},
			Stage:               "GA",
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create role: %v", err)
	}

	email := createSA(t, svc, "subset-sa")
	resource := "projects/" + testProject + "/serviceAccounts/" + email

	if _, err := svc.Projects.ServiceAccounts.SetIamPolicy(resource, &iamv1.SetIamPolicyRequest{
		Policy: &iamv1.Policy{
			Bindings: []*iamv1.Binding{{
				Role:    parent + "/roles/actAsOnly",
				Members: []string{"user:alice@example.com"},
			}},
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("SetIamPolicy: %v", err)
	}

	resp, err := svc.Projects.ServiceAccounts.TestIamPermissions(resource,
		&iamv1.TestIamPermissionsRequest{
			Permissions: []string{"iam.serviceAccounts.actAs", "iam.serviceAccounts.delete"},
		}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("TestIamPermissions: %v", err)
	}

	if len(resp.Permissions) != 1 || resp.Permissions[0] != "iam.serviceAccounts.actAs" {
		t.Fatalf("expected only actAs held, got %v", resp.Permissions)
	}
}

// TestSDKGCPIAMServiceAccountUndelete guards the MEDIUM finding: a recently
// deleted SA can be restored via Undelete.
func TestSDKGCPIAMServiceAccountUndelete(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	email := createSA(t, svc, "restore-me")
	name := "projects/-/serviceAccounts/" + email

	if _, err := svc.Projects.ServiceAccounts.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	resp, err := svc.Projects.ServiceAccounts.Undelete(name,
		&iamv1.UndeleteServiceAccountRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Undelete: %v", err)
	}

	if resp.RestoredAccount == nil || resp.RestoredAccount.Email != email {
		t.Fatalf("Undelete did not return restored account: %+v", resp.RestoredAccount)
	}

	// The account is queryable again after restore.
	if _, err := svc.Projects.ServiceAccounts.Get(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Get after Undelete: %v", err)
	}
}

// TestSDKGCPIAMRoleUndelete guards the MEDIUM finding: Roles.Undelete restores
// a deleted custom role (routeRoles previously ignored the verb → 405).
func TestSDKGCPIAMRoleUndelete(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	parent := "projects/" + testProject
	name := parent + "/roles/undeleteMe"

	if _, err := svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
		RoleId: "undeleteMe",
		Role: &iamv1.Role{
			Title:               "Undelete Me",
			IncludedPermissions: []string{"compute.instances.get"},
			Stage:               "GA",
		},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create role: %v", err)
	}

	if _, err := svc.Projects.Roles.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Delete role: %v", err)
	}

	restored, err := svc.Projects.Roles.Undelete(name, &iamv1.UndeleteRoleRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Undelete role: %v", err)
	}

	if restored.Name != name {
		t.Fatalf("restored role name %q, want %q", restored.Name, name)
	}

	got, err := svc.Projects.Roles.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after Undelete: %v", err)
	}

	if len(got.IncludedPermissions) != 1 {
		t.Fatalf("restored role lost permissions: %v", got.IncludedPermissions)
	}
}

var uniqueIDRe = regexp.MustCompile(`^[1-9][0-9]{20}$`)

// TestSDKGCPIAMServiceAccountIdentity guards the MEDIUM finding: uniqueId is a
// stable 21-digit numeric, oauth2ClientId equals it, and etag is populated.
func TestSDKGCPIAMServiceAccountIdentity(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	created := func() *iamv1.ServiceAccount {
		sa, err := svc.Projects.ServiceAccounts.Create("projects/"+testProject,
			&iamv1.CreateServiceAccountRequest{AccountId: "identity-sa"}).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Create: %v", err)
		}

		return sa
	}()

	if !uniqueIDRe.MatchString(created.UniqueId) {
		t.Fatalf("uniqueId %q is not a 21-digit numeric", created.UniqueId)
	}

	if created.Oauth2ClientId != created.UniqueId {
		t.Fatalf("oauth2ClientId %q != uniqueId %q", created.Oauth2ClientId, created.UniqueId)
	}

	if created.Etag == "" {
		t.Fatal("etag is empty, want populated")
	}

	// uniqueId is stable across Get.
	got, err := svc.Projects.ServiceAccounts.Get(
		"projects/-/serviceAccounts/" + created.Email).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.UniqueId != created.UniqueId {
		t.Fatalf("uniqueId not stable: create=%q get=%q", created.UniqueId, got.UniqueId)
	}
}

// TestSDKGCPIAMListReflectsDisabled guards the MEDIUM finding: List must
// reflect the disabled bit, not just Get.
func TestSDKGCPIAMListReflectsDisabled(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	email := createSA(t, svc, "toggle-sa")
	resource := "projects/" + testProject + "/serviceAccounts/" + email

	if _, err := svc.Projects.ServiceAccounts.Disable(resource,
		&iamv1.DisableServiceAccountRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("Disable: %v", err)
	}

	list, err := svc.Projects.ServiceAccounts.List("projects/" + testProject).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	var found *iamv1.ServiceAccount

	for _, sa := range list.Accounts {
		if sa.Email == email {
			found = sa
			break
		}
	}

	if found == nil {
		t.Fatalf("SA %s missing from list", email)
	}

	if !found.Disabled {
		t.Fatal("List did not reflect disabled=true")
	}
}

// TestSDKGCPIAMKeyDisableEnable guards SA-key lifecycle depth: Keys.Disable
// sets disabled=true (with a disableReason) on Get and List, and Keys.Enable
// clears it again, mirroring projects.serviceAccounts.keys.disable/enable.
func TestSDKGCPIAMKeyDisableEnable(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	email := createSA(t, svc, "key-toggle-sa")
	saResource := "projects/-/serviceAccounts/" + email

	created, err := svc.Projects.ServiceAccounts.Keys.Create(saResource,
		&iamv1.CreateServiceAccountKeyRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Keys.Create: %v", err)
	}

	if created.Disabled {
		t.Fatal("freshly created key reports disabled=true")
	}

	if _, err := svc.Projects.ServiceAccounts.Keys.Disable(created.Name,
		&iamv1.DisableServiceAccountKeyRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("Keys.Disable: %v", err)
	}

	got, err := svc.Projects.ServiceAccounts.Keys.Get(created.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Keys.Get after Disable: %v", err)
	}

	if !got.Disabled {
		t.Fatal("Get did not reflect disabled=true after Keys.Disable")
	}

	if got.DisableReason == "" {
		t.Fatal("disabled key has no disableReason")
	}

	listed, err := svc.Projects.ServiceAccounts.Keys.List(saResource).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Keys.List after Disable: %v", err)
	}

	var listedKey *iamv1.ServiceAccountKey

	for _, k := range listed.Keys {
		if k.Name == created.Name {
			listedKey = k
			break
		}
	}

	if listedKey == nil {
		t.Fatalf("key %s missing from List", created.Name)
	}

	if !listedKey.Disabled {
		t.Fatal("List did not reflect disabled=true after Keys.Disable")
	}

	if _, err := svc.Projects.ServiceAccounts.Keys.Enable(created.Name,
		&iamv1.EnableServiceAccountKeyRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("Keys.Enable: %v", err)
	}

	got, err = svc.Projects.ServiceAccounts.Keys.Get(created.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Keys.Get after Enable: %v", err)
	}

	if got.Disabled {
		t.Fatal("Get still reports disabled=true after Keys.Enable")
	}

	if got.DisableReason != "" {
		t.Fatalf("re-enabled key still has disableReason %q", got.DisableReason)
	}
}

// TestSDKGCPIAMKeyFileAndValidity guards the MEDIUM finding: Keys.Create returns
// a base64 credentials file (parseable service_account JSON) and populated
// validAfterTime/validBeforeTime.
func TestSDKGCPIAMKeyFileAndValidity(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	email := createSA(t, svc, "key-file-sa")
	resource := "projects/-/serviceAccounts/" + email

	key, err := svc.Projects.ServiceAccounts.Keys.Create(resource,
		&iamv1.CreateServiceAccountKeyRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Keys.Create: %v", err)
	}

	if key.ValidAfterTime == "" || key.ValidBeforeTime == "" {
		t.Fatalf("validity window empty: after=%q before=%q", key.ValidAfterTime, key.ValidBeforeTime)
	}

	const wantNeverExpire = "9999-12-31T23:59:59Z"
	if key.ValidBeforeTime != wantNeverExpire {
		t.Fatalf("validBeforeTime = %q, want %q (default keys never expire)", key.ValidBeforeTime, wantNeverExpire)
	}

	got, err := svc.Projects.ServiceAccounts.Keys.Get(key.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Keys.Get: %v", err)
	}

	if got.ValidBeforeTime != wantNeverExpire {
		t.Fatalf("Keys.Get validBeforeTime = %q, want %q", got.ValidBeforeTime, wantNeverExpire)
	}

	raw, err := base64.StdEncoding.DecodeString(key.PrivateKeyData)
	if err != nil {
		t.Fatalf("privateKeyData is not base64: %v", err)
	}

	var keyFile map[string]any
	if err := json.Unmarshal(raw, &keyFile); err != nil {
		t.Fatalf("privateKeyData is not a JSON credentials file: %v", err)
	}

	if keyFile["type"] != "service_account" {
		t.Fatalf("key file type = %v, want service_account", keyFile["type"])
	}

	if keyFile["client_email"] != email {
		t.Fatalf("key file client_email = %v, want %s", keyFile["client_email"], email)
	}

	if _, ok := keyFile["private_key"]; !ok {
		t.Fatal("key file missing private_key field")
	}
}

// TestSDKGCPIAMSetIamPolicyEtagConcurrency guards the LOW finding: a stale etag
// on setIamPolicy is rejected with 409 ABORTED (optimistic concurrency).
func TestSDKGCPIAMSetIamPolicyEtagConcurrency(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	email := createSA(t, svc, "etag-sa")
	resource := "projects/" + testProject + "/serviceAccounts/" + email

	first, err := svc.Projects.ServiceAccounts.SetIamPolicy(resource, &iamv1.SetIamPolicyRequest{
		Policy: &iamv1.Policy{
			Bindings: []*iamv1.Binding{{Role: "roles/iam.serviceAccountUser", Members: []string{"user:a@x.com"}}},
		},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SetIamPolicy #1: %v", err)
	}

	if first.Etag == "" {
		t.Fatal("first policy returned empty etag")
	}

	// A write carrying the fresh etag succeeds and advances the etag.
	second, err := svc.Projects.ServiceAccounts.SetIamPolicy(resource, &iamv1.SetIamPolicyRequest{
		Policy: &iamv1.Policy{
			Etag:     first.Etag,
			Bindings: []*iamv1.Binding{{Role: "roles/viewer", Members: []string{"user:b@x.com"}}},
		},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SetIamPolicy #2 (fresh etag): %v", err)
	}

	if second.Etag == first.Etag {
		t.Fatal("etag did not advance after a successful write")
	}

	// Replaying the now-stale first etag must be rejected with 409 ABORTED.
	_, err = svc.Projects.ServiceAccounts.SetIamPolicy(resource, &iamv1.SetIamPolicyRequest{
		Policy: &iamv1.Policy{
			Etag:     first.Etag,
			Bindings: []*iamv1.Binding{{Role: "roles/editor", Members: []string{"user:c@x.com"}}},
		},
	}).Context(ctx).Do()
	if err == nil {
		t.Fatal("stale-etag SetIamPolicy: expected error, got nil")
	}

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *googleapi.Error, got %T: %v", err, err)
	}

	if apiErr.Code != 409 {
		t.Fatalf("stale-etag: got HTTP %d, want 409", apiErr.Code)
	}

	// A write with no etag overwrites blindly, even over a stored policy (T4-14).
	blind, err := svc.Projects.ServiceAccounts.SetIamPolicy(resource, &iamv1.SetIamPolicyRequest{
		Policy: &iamv1.Policy{
			Bindings: []*iamv1.Binding{{Role: "roles/editor", Members: []string{"user:d@x.com"}}},
		},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("blind SetIamPolicy: %v", err)
	}

	if blind.Etag == second.Etag || len(blind.Bindings) != 1 || blind.Bindings[0].Role != "roles/editor" {
		t.Fatalf("blind set = %+v, want d's editor binding under a new etag", blind)
	}
}

// TestSDKGCPIAMListPagination guards the LOW finding: List honors
// pageSize/pageToken and returns nextPageToken, and roles carry an etag.
func TestSDKGCPIAMListPagination(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	for _, id := range []string{"page-a", "page-b", "page-c"} {
		createSA(t, svc, id)
	}

	first, err := svc.Projects.ServiceAccounts.List("projects/" + testProject).
		PageSize(2).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List page 1: %v", err)
	}

	if len(first.Accounts) != 2 {
		t.Fatalf("page 1 returned %d accounts, want 2", len(first.Accounts))
	}

	if first.NextPageToken == "" {
		t.Fatal("page 1 missing nextPageToken")
	}

	second, err := svc.Projects.ServiceAccounts.List("projects/" + testProject).
		PageSize(2).PageToken(first.NextPageToken).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List page 2: %v", err)
	}

	if len(second.Accounts) != 1 {
		t.Fatalf("page 2 returned %d accounts, want 1", len(second.Accounts))
	}

	if second.NextPageToken != "" {
		t.Fatal("page 2 should be the last page (empty nextPageToken)")
	}

	// Roles carry a populated etag.
	if _, err := svc.Projects.Roles.Create("projects/"+testProject, &iamv1.CreateRoleRequest{
		RoleId: "etag_role",
		Role:   &iamv1.Role{Title: "Etag Role", Stage: "GA"},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("Create role: %v", err)
	}

	got, err := svc.Projects.Roles.Get("projects/" + testProject + "/roles/etag_role").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get role: %v", err)
	}

	if got.Etag == "" {
		t.Fatal("role etag is empty, want populated")
	}
}

const (
	bigListCount = 150 // exceeds the default page size so multiple pages are forced
	pageWindow   = 40  // small page size to force several round-trips
	maxPages     = 100 // loop guard so a pagination bug can't spin forever
)

// TestSDKGCPIAMListPaginationNoDupsOrSkips guards the pagination-stability bug:
// service accounts and roles are stored in random map order, so an offset page
// token over an unsorted slice used to duplicate or skip entries across pages.
// Walking every page must yield each resource exactly once.
func TestSDKGCPIAMListPaginationNoDupsOrSkips(t *testing.T) {
	svc := newSDKService(t)
	ctx := context.Background()

	wantSAs := make(map[string]bool, bigListCount)
	for i := range bigListCount {
		wantSAs[createSA(t, svc, fmt.Sprintf("sa-%03d", i))] = true
	}

	gotSAs := map[string]bool{}
	token := ""

	for page := 0; page < maxPages; page++ {
		resp, err := svc.Projects.ServiceAccounts.List("projects/" + testProject).
			PageSize(pageWindow).PageToken(token).Context(ctx).Do()
		if err != nil {
			t.Fatalf("SA List page %d: %v", page, err)
		}

		for _, sa := range resp.Accounts {
			if gotSAs[sa.Email] {
				t.Fatalf("service account %q returned on more than one page", sa.Email)
			}

			gotSAs[sa.Email] = true
		}

		token = resp.NextPageToken
		if token == "" {
			break
		}
	}

	assertSameKeys(t, "service accounts", wantSAs, gotSAs)

	wantRoles := make(map[string]bool, bigListCount)
	for i := range bigListCount {
		id := fmt.Sprintf("role_%03d", i)
		if _, err := svc.Projects.Roles.Create("projects/"+testProject, &iamv1.CreateRoleRequest{
			RoleId: id,
			Role:   &iamv1.Role{Title: "Role " + id, Stage: "GA"},
		}).Context(ctx).Do(); err != nil {
			t.Fatalf("Create role %s: %v", id, err)
		}

		wantRoles["projects/"+testProject+"/roles/"+id] = true
	}

	gotRoles := map[string]bool{}
	token = ""

	for page := 0; page < maxPages; page++ {
		resp, err := svc.Projects.Roles.List("projects/" + testProject).
			PageSize(pageWindow).PageToken(token).Context(ctx).Do()
		if err != nil {
			t.Fatalf("Roles List page %d: %v", page, err)
		}

		for _, ro := range resp.Roles {
			if gotRoles[ro.Name] {
				t.Fatalf("role %q returned on more than one page", ro.Name)
			}

			gotRoles[ro.Name] = true
		}

		token = resp.NextPageToken
		if token == "" {
			break
		}
	}

	assertSameKeys(t, "roles", wantRoles, gotRoles)
}

// assertSameKeys fails if got and want don't hold exactly the same key set.
func assertSameKeys(t *testing.T, what string, want, got map[string]bool) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("%s: paged %d unique, want %d (dup or skip across pages)", what, len(got), len(want))
	}

	for k := range want {
		if !got[k] {
			t.Fatalf("%s: %q missing from paged union", what, k)
		}
	}
}

// TestSDKGCPIAMKeyExpiryMatchesCertificate pins that a key's validBeforeTime is
// the end of its certificate, and that only user-managed keys never expire.
func TestSDKGCPIAMKeyExpiryMatchesCertificate(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "expiry-sa")

	if _, err := svc.Projects.ServiceAccounts.Keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do(); err != nil {
		t.Fatal(err)
	}

	// Signing creates the Google-managed key.
	if _, err := svc.Projects.ServiceAccounts.SignBlob(sa.Name, &iamv1.SignBlobRequest{BytesToSign: "aGk="}).Do(); err != nil {
		t.Fatal(err)
	}

	list, err := svc.Projects.ServiceAccounts.Keys.List(sa.Name).Do()
	if err != nil || len(list.Keys) != 2 {
		t.Fatalf("list keys = %+v, %v, want 2 keys", list, err)
	}

	for _, k := range list.Keys {
		neverExpires := k.ValidBeforeTime == "9999-12-31T23:59:59Z"
		if neverExpires != (k.KeyType == "USER_MANAGED") {
			t.Errorf("%s key validBeforeTime = %q", k.KeyType, k.ValidBeforeTime)
		}

		got, err := svc.Projects.ServiceAccounts.Keys.Get(k.Name).PublicKeyType("TYPE_X509_PEM_FILE").Do()
		if err != nil {
			t.Fatal(err)
		}

		raw, err := base64.StdEncoding.DecodeString(got.PublicKeyData)
		if err != nil {
			t.Fatal(err)
		}

		block, _ := pem.Decode(raw)
		if block == nil {
			t.Fatalf("publicKeyData is not PEM: %q", raw)
		}

		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}

		if end := cert.NotAfter.UTC().Format(time.RFC3339); end != k.ValidBeforeTime {
			t.Errorf("%s certificate ends %s, validBeforeTime %s", k.KeyType, end, k.ValidBeforeTime)
		}
	}
}

// TestTestIamPermissionsRejectsWildcards guards the documented rule that a
// permission with a wildcard is not allowed, before and after a policy is set.
func TestTestIamPermissionsRejectsWildcards(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "wild-sa")
	path := "/v1/" + sa.Name + ":testIamPermissions"

	for _, perm := range []string{"*", "storage.*", "iam.serviceAccounts.*"} {
		code, out := iamCall(t, svc, http.MethodPost, path, `{"permissions":["iam.serviceAccounts.get","`+perm+`"]}`, "")
		requireErrorBody(t, code, out, "Permission "+perm+" is not valid: permissions with wildcards are not allowed.")
	}

	code, out := iamCall(t, svc, http.MethodPost, path, `{"permissions":["iam.serviceAccounts.get","iam.serviceAccounts.actAs"]}`, "")
	if held, _ := out["permissions"].([]any); code != http.StatusOK || len(held) != 2 {
		t.Fatalf("plain permissions: HTTP %d %v", code, out)
	}
}
