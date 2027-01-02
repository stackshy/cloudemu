package iam_test

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"
)

func TestServiceAccountUniqueIDAndLookup(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "uid-sa")

	byID, err := svc.Projects.ServiceAccounts.Get("projects/-/serviceAccounts/" + sa.UniqueId).Do()
	if err != nil || byID.Email != sa.Email {
		t.Fatalf("get by uniqueId: %+v, %v", byID, err)
	}

	if _, err = svc.Projects.ServiceAccounts.Delete(sa.Name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if again := newSA(t, svc, "uid-sa"); again.UniqueId == sa.UniqueId {
		t.Fatalf("recreated account kept uniqueId %s", sa.UniqueId)
	}
}

func TestServiceAccountTextLimits(t *testing.T) {
	svc := newSDKService(t)

	_, err := svc.Projects.ServiceAccounts.Create("projects/"+testProject, &iamv1.CreateServiceAccountRequest{
		AccountId:      "long-name",
		ServiceAccount: &iamv1.ServiceAccount{DisplayName: strings.Repeat("a", 101)},
	}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	sa := newSA(t, svc, "text-sa")
	_, err = svc.Projects.ServiceAccounts.Patch(sa.Name, &iamv1.PatchServiceAccountRequest{
		ServiceAccount: &iamv1.ServiceAccount{Description: strings.Repeat("a", 257)},
		UpdateMask:     "description",
	}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
}

func TestServiceAccountPolicyConditionsAndMembers(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "policy-sa")
	cond := &iamv1.Binding{
		Role: "roles/iam.serviceAccountUser", Members: []string{"user:a@example.com"},
		Condition: &iamv1.Expr{Title: "t", Expression: "request.time < timestamp('2030-01-01T00:00:00Z')"},
	}
	set := func(p *iamv1.Policy) (*iamv1.Policy, error) {
		return svc.Projects.ServiceAccounts.SetIamPolicy(sa.Name, &iamv1.SetIamPolicyRequest{Policy: p}).Do()
	}

	_, err := set(&iamv1.Policy{Bindings: []*iamv1.Binding{cond}})
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	_, err = set(&iamv1.Policy{Bindings: []*iamv1.Binding{{Role: "roles/viewer", Members: []string{"nobody"}}}})
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	stored, err := set(&iamv1.Policy{Version: 3, Bindings: []*iamv1.Binding{cond}})
	if err != nil || stored.Bindings[0].Condition == nil || stored.Bindings[0].Condition.Title != "t" {
		t.Fatalf("conditional policy = %+v, %v", stored, err)
	}

	_, err = set(&iamv1.Policy{Version: 1, Etag: stored.Etag})
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	_, err = set(&iamv1.Policy{Version: 3, Etag: "BwXXXXXXXXA="})
	requireAPIError(t, err, http.StatusConflict, "ABORTED")
}

func TestServiceAccountKeyLimitsAndAlgorithms(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "keys-sa")
	create := func(req *iamv1.CreateServiceAccountKeyRequest) (*iamv1.ServiceAccountKey, error) {
		return svc.Projects.ServiceAccounts.Keys.Create(sa.Name, req).Do()
	}

	_, err := create(&iamv1.CreateServiceAccountKeyRequest{KeyAlgorithm: "KEY_ALG_RSA_1024"})
	requireAPIError(t, err, http.StatusNotImplemented, "UNIMPLEMENTED")

	key, err := create(&iamv1.CreateServiceAccountKeyRequest{KeyAlgorithm: "KEY_ALG_RSA_2048"})
	if err != nil || key.KeyAlgorithm != "KEY_ALG_RSA_2048" {
		t.Fatalf("2048 key = %+v, %v", key, err)
	}

	raw, err := base64.StdEncoding.DecodeString(key.PrivateKeyData)
	if err != nil {
		t.Fatal(err)
	}

	var file struct {
		ClientID   string `json:"client_id"`
		PrivateKey string `json:"private_key"`
	}

	if err = json.Unmarshal(raw, &file); err != nil || file.ClientID != sa.UniqueId {
		t.Fatalf("client_id = %q, want %q (%v)", file.ClientID, sa.UniqueId, err)
	}

	block, _ := pem.Decode([]byte(file.PrivateKey))
	if block == nil || len(block.Headers) != 0 {
		t.Fatalf("private_key must be a headerless PEM: %q", file.PrivateKey)
	}

	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}

	if priv, ok := parsed.(*rsa.PrivateKey); !ok || priv.N.BitLen() != 2048 {
		t.Fatalf("key = %T, want a 2048-bit RSA key", parsed)
	}

	requireKeyAlgorithm(t, svc, key.Name, "KEY_ALG_RSA_2048")

	_, err = create(&iamv1.CreateServiceAccountKeyRequest{KeyAlgorithm: "KEY_ALG_DSA"})
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	_, err = create(&iamv1.CreateServiceAccountKeyRequest{PrivateKeyType: "TYPE_PKCS12_FILE"})
	requireAPIError(t, err, http.StatusNotImplemented, "UNIMPLEMENTED")

	for range 9 {
		if _, err = create(&iamv1.CreateServiceAccountKeyRequest{}); err != nil {
			t.Fatalf("create key: %v", err)
		}
	}

	_, err = create(&iamv1.CreateServiceAccountKeyRequest{})
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
}

// requireKeyAlgorithm checks that get and list report want for the key.
func requireKeyAlgorithm(t *testing.T, svc *iamv1.Service, name, want string) {
	t.Helper()

	got, err := svc.Projects.ServiceAccounts.Keys.Get(name).Do()
	if err != nil || got.KeyAlgorithm != want {
		t.Fatalf("get key = %+v, %v; want %s", got, err, want)
	}

	account, _, _ := strings.Cut(name, "/keys/")

	list, err := svc.Projects.ServiceAccounts.Keys.List(account).Do()
	if err != nil {
		t.Fatalf("list keys: %v", err)
	}

	for _, k := range list.Keys {
		if k.Name == name && k.KeyAlgorithm == want {
			return
		}
	}

	t.Fatalf("list keys = %+v, want %s as %s", list.Keys, name, want)
}

// TestKeyAlgorithmSurvivesSnapshot pins that the reported algorithm matches the
// stored key material across snapshot/restore, even when an older snapshot
// labeled a 2048-bit key as KEY_ALG_RSA_1024, and that a key without headers
// reads as 2048.
func TestKeyAlgorithmSurvivesSnapshot(t *testing.T) {
	ctx := context.Background()
	serve := func(drv iamdriver.IAM) *iamv1.Service {
		ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: drv}))
		t.Cleanup(ts.Close)

		svc, err := iamv1.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}

		return svc
	}

	first := cloudemu.NewGCP(config.WithGCPProjects(testProject, "p-a", "p-b"))
	svc := serve(first.IAM)
	sa := newSA(t, svc, "alg-sa")

	created, err := svc.Projects.ServiceAccounts.Keys.Create(sa.Name,
		&iamv1.CreateServiceAccountKeyRequest{KeyAlgorithm: "KEY_ALG_RSA_2048"}).Do()
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a pre-fix snapshot that stored a 2048-bit key with a 1024 label.
	rawFile, err := base64.StdEncoding.DecodeString(created.PrivateKeyData)
	if err != nil {
		t.Fatal(err)
	}

	var file struct {
		PrivateKey string `json:"private_key"`
	}

	if err = json.Unmarshal(rawFile, &file); err != nil {
		t.Fatal(err)
	}

	block, _ := pem.Decode([]byte(file.PrivateKey))
	if block == nil {
		t.Fatal("missing PEM block in created key")
	}

	mislabeled := string(pem.EncodeToMemory(&pem.Block{
		Type:    "PRIVATE KEY",
		Headers: map[string]string{"Key-Algorithm": "KEY_ALG_RSA_1024"},
		Bytes:   block.Bytes,
	}))
	if err = first.IAM.ImportAccessKey(ctx, sa.Email, "mislabeled", mislabeled); err != nil {
		t.Fatal(err)
	}

	// A key from an older snapshot carries no algorithm.
	if err = first.IAM.ImportAccessKey(ctx, sa.Email, "oldkey", "secret"); err != nil {
		t.Fatal(err)
	}

	raw, err := snapshottest.Take(ctx, first.IAM, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	second := cloudemu.NewGCP(config.WithGCPProjects(testProject, "p-a", "p-b"))
	if err = second.IAM.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	svc = serve(second.IAM)
	requireKeyAlgorithm(t, svc, created.Name, "KEY_ALG_RSA_2048")
	requireKeyAlgorithm(t, svc, sa.Name+"/keys/mislabeled", "KEY_ALG_RSA_2048")
	requireKeyAlgorithm(t, svc, sa.Name+"/keys/oldkey", "KEY_ALG_RSA_2048")
}

func TestCustomRoleRulesAndDeletedState(t *testing.T) {
	svc := newSDKService(t)
	parent := "projects/" + testProject
	create := func(id, stage string) (*iamv1.Role, error) {
		return svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{
			RoleId: id,
			Role:   &iamv1.Role{Title: "r", Stage: stage, IncludedPermissions: []string{"storage.buckets.get"}},
		}).Do()
	}

	_, err := create("ab", "GA")
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
	_, err = create("has-dash", "GA")
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
	_, err = create("badStage", "FINAL")
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	for _, long := range []*iamv1.Role{
		{Title: strings.Repeat("t", 101)}, {Description: strings.Repeat("d", 301)},
	} {
		_, err = svc.Projects.Roles.Create(parent, &iamv1.CreateRoleRequest{RoleId: "longText", Role: long}).Do()
		requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
	}

	r, err := create("goodRole", "GA")
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	_, err = svc.Projects.Roles.Delete(r.Name).Etag("c3RhbGU=").Do()
	requireAPIError(t, err, http.StatusConflict, "ABORTED")

	if _, err = svc.Projects.Roles.Delete(r.Name).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	got, err := svc.Projects.Roles.Get(r.Name).Do()
	if err != nil || !got.Deleted {
		t.Fatalf("get deleted role = %+v, %v; want deleted=true", got, err)
	}

	_, err = svc.Projects.Roles.Delete(r.Name).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
	_, err = create("goodRole", "GA")
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")

	if _, err = svc.Projects.Roles.Undelete(r.Name, &iamv1.UndeleteRoleRequest{Etag: got.Etag}).Do(); err != nil {
		t.Fatalf("undelete: %v", err)
	}

	_, err = svc.Projects.Roles.Undelete(r.Name, &iamv1.UndeleteRoleRequest{}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
}

// TestIAMStateSurvivesRestore pins that disabled state, resource policy and
// tombstones live in the persisted providers, not in the handler.
func TestIAMStateSurvivesRestore(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject, "p-a", "p-b"))

	serve := func() *iamv1.Service {
		ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM, ResourceIAM: cloud.ResourceIAM}))
		t.Cleanup(ts.Close)

		svc, err := iamv1.NewService(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}

		return svc
	}

	svc := serve()
	sa := newSA(t, svc, "keep-sa")
	gone := newSA(t, svc, "gone-sa")

	if _, err := svc.Projects.ServiceAccounts.Disable(sa.Name, &iamv1.DisableServiceAccountRequest{}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.ServiceAccounts.SetIamPolicy(sa.Name, &iamv1.SetIamPolicyRequest{Policy: &iamv1.Policy{
		Bindings: []*iamv1.Binding{{Role: "roles/viewer", Members: []string{"user:a@example.com"}}},
	}}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Projects.ServiceAccounts.Delete(gone.Name).Do(); err != nil {
		t.Fatal(err)
	}

	// A new handler over the same providers is what a restart looks like once
	// the providers are restored.
	svc = serve()

	got, err := svc.Projects.ServiceAccounts.Get(sa.Name).Do()
	if err != nil || !got.Disabled {
		t.Fatalf("disabled bit lost: %+v, %v", got, err)
	}

	pol, err := svc.Projects.ServiceAccounts.GetIamPolicy(sa.Name).Do()
	if err != nil || len(pol.Bindings) != 1 {
		t.Fatalf("policy lost: %+v, %v", pol, err)
	}

	name := "projects/" + testProject + "/serviceAccounts/" + gone.UniqueId
	if _, err = svc.Projects.ServiceAccounts.Undelete(name, &iamv1.UndeleteServiceAccountRequest{}).Do(); err != nil {
		t.Fatalf("tombstone lost: %v", err)
	}
}

// TestKeyReadsOmitPrivateKeyType: privateKeyType is only provided in
// keys.create responses, not by keys.get or keys.list.
func TestKeyReadsOmitPrivateKeyType(t *testing.T) {
	svc := newSDKService(t)
	sa := newSA(t, svc, "keytype-sa")

	created, err := svc.Projects.ServiceAccounts.Keys.Create(sa.Name, &iamv1.CreateServiceAccountKeyRequest{}).Do()
	if err != nil || created.PrivateKeyType != "TYPE_GOOGLE_CREDENTIALS_FILE" {
		t.Fatalf("create: privateKeyType %q, %v", created.PrivateKeyType, err)
	}

	got, err := svc.Projects.ServiceAccounts.Keys.Get(created.Name).Do()
	if err != nil || got.PrivateKeyType != "" || got.KeyAlgorithm != "KEY_ALG_RSA_2048" {
		t.Errorf("get: %+v, %v; want no privateKeyType", got, err)
	}

	list, err := svc.Projects.ServiceAccounts.Keys.List(sa.Name).Do()
	if err != nil || len(list.Keys) != 1 || list.Keys[0].PrivateKeyType != "" {
		t.Errorf("list: %+v, %v; want one key without privateKeyType", list, err)
	}
}
