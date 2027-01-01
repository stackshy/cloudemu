package secretmanager_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	sm "google.golang.org/api/secretmanager/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stretchr/testify/require"
)

// newSMServiceRaw is like newSMService but also returns the server's base URL
// so a test can bypass the SDK and issue a raw HTTP request, needed to
// reproduce a truly empty request body, which google-api-go-client never
// sends (it always marshals a zero-value request struct as "{}").
func newSMServiceRaw(t *testing.T) (*sm.Service, string) {
	t.Helper()

	cloud := cloudemu.NewGCP(config.WithGCPProjects("demo"))
	srv := gcpserver.New(gcpserver.Drivers{SecretManager: cloud.SecretManager})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := sm.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("secretmanager.NewService: %v", err)
	}

	return svc, ts.URL
}

// mustCreateSecret creates an empty (GCP-style) secret container.
func mustCreateSecret(t *testing.T, svc *sm.Service, id string) string {
	t.Helper()

	if _, err := svc.Projects.Secrets.Create(testParent, &sm.Secret{
		Replication: &sm.Replication{Automatic: &sm.Automatic{}},
	}).SecretId(id).Context(context.Background()).Do(); err != nil {
		t.Fatalf("Create(%s): %v", id, err)
	}

	return testParent + "/secrets/" + id
}

// TestSDKVersionIntegerNaming proves versions are numbered 1,2,3… and are
// addressable by their integer id (audit: AddSecretVersion version naming).
func TestSDKVersionIntegerNaming(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "int-named")

	v1, err := svc.Projects.Secrets.AddVersion(name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("one")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("AddVersion: %v", err)
	}

	if !strings.HasSuffix(v1.Name, "/versions/1") {
		t.Fatalf("v1 name = %q, want .../versions/1", v1.Name)
	}

	// Address the version by its integer id.
	got, err := svc.Projects.Secrets.Versions.Access(name + "/versions/1").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Access(versions/1): %v", err)
	}

	if got.Payload.Data != encode("one") {
		t.Fatalf("payload = %q, want %q", got.Payload.Data, encode("one"))
	}

	v2, err := svc.Projects.Secrets.AddVersion(name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("two")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("AddVersion(2): %v", err)
	}

	if !strings.HasSuffix(v2.Name, "/versions/2") {
		t.Fatalf("v2 name = %q, want .../versions/2", v2.Name)
	}
}

// TestSDKVersionLifecycle proves disable/enable/destroy transition state and
// gate :access (audit: destroy, disable/enable, per-version state).
func TestSDKVersionLifecycle(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "lifecycle")

	v1, err := svc.Projects.Secrets.AddVersion(name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("secret")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("AddVersion: %v", err)
	}

	// Disable → state DISABLED, access blocked with FAILED_PRECONDITION (400).
	dis, err := svc.Projects.Secrets.Versions.Disable(v1.Name, &sm.DisableSecretVersionRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Disable: %v", err)
	}

	if dis.State != "DISABLED" {
		t.Fatalf("state after Disable = %q, want DISABLED", dis.State)
	}

	_, err = svc.Projects.Secrets.Versions.Access(v1.Name).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("Access(disabled): got %v, want 400 FAILED_PRECONDITION", err)
	}

	// Get still reports metadata for a disabled version.
	meta, err := svc.Projects.Secrets.Versions.Get(v1.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get(disabled): %v", err)
	}

	if meta.State != "DISABLED" {
		t.Fatalf("Get state = %q, want DISABLED", meta.State)
	}

	// Enable → access works again.
	en, err := svc.Projects.Secrets.Versions.Enable(v1.Name, &sm.EnableSecretVersionRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Enable: %v", err)
	}

	if en.State != "ENABLED" {
		t.Fatalf("state after Enable = %q, want ENABLED", en.State)
	}

	if _, err := svc.Projects.Secrets.Versions.Access(v1.Name).Context(ctx).Do(); err != nil {
		t.Fatalf("Access after Enable: %v", err)
	}

	// Destroy → state DESTROYED, destroyTime stamped, payload gone, access fails.
	des, err := svc.Projects.Secrets.Versions.Destroy(v1.Name, &sm.DestroySecretVersionRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}

	if des.State != "DESTROYED" {
		t.Fatalf("state after Destroy = %q, want DESTROYED", des.State)
	}

	if des.DestroyTime == "" {
		t.Fatal("DestroyTime empty after Destroy, want a timestamp")
	}

	_, err = svc.Projects.Secrets.Versions.Access(v1.Name).Context(ctx).Do()
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("Access(destroyed): got %v, want 400 FAILED_PRECONDITION", err)
	}
}

// TestSDKDestroyedVersionLifecycleIs400 proves an illegal state transition on a
// version, destroy/disable/enable applied to an already-DESTROYED version,
// surfaces as HTTP 400 FAILED_PRECONDITION (real GCP), not the 409 that the
// shared gcprest FailedPrecondition mapping would otherwise produce.
func TestSDKDestroyedVersionLifecycleIs400(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "illegal-transition")

	v1, err := svc.Projects.Secrets.AddVersion(name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("secret")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("AddVersion: %v", err)
	}

	if _, err := svc.Projects.Secrets.Versions.Destroy(v1.Name, &sm.DestroySecretVersionRequest{}).Context(ctx).Do(); err != nil {
		t.Fatalf("Destroy: %v", err)
	}

	var gerr *googleapi.Error

	// Re-destroy an already-destroyed version → 400 FAILED_PRECONDITION.
	_, err = svc.Projects.Secrets.Versions.Destroy(v1.Name, &sm.DestroySecretVersionRequest{}).Context(ctx).Do()
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("Destroy(destroyed): got %v, want 400 FAILED_PRECONDITION", err)
	}
	assertNoCodePrefix(t, gerr.Message)

	// Disable a destroyed version → 400 FAILED_PRECONDITION.
	_, err = svc.Projects.Secrets.Versions.Disable(v1.Name, &sm.DisableSecretVersionRequest{}).Context(ctx).Do()
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("Disable(destroyed): got %v, want 400 FAILED_PRECONDITION", err)
	}
	assertNoCodePrefix(t, gerr.Message)

	// Enable a destroyed version → 400 FAILED_PRECONDITION.
	_, err = svc.Projects.Secrets.Versions.Enable(v1.Name, &sm.EnableSecretVersionRequest{}).Context(ctx).Do()
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("Enable(destroyed): got %v, want 400 FAILED_PRECONDITION", err)
	}
	assertNoCodePrefix(t, gerr.Message)
}

// assertNoCodePrefix fails if msg contains one of cloudemu's internal
// canonical error-code names followed by a colon, the shape err.Error()
// produces for a *cerrors.Error, as opposed to cerrors.Message(err). Real
// Secret Manager never prefixes its error messages with an internal
// error-taxonomy name.
func assertNoCodePrefix(t *testing.T, msg string) {
	t.Helper()

	for _, prefix := range []string{"NotFound:", "AlreadyExists:", "InvalidArgument:", "FailedPrecondition:", "Internal:"} {
		if strings.Contains(msg, prefix) {
			t.Errorf("wire error message %q leaks internal code prefix %q", msg, prefix)
		}
	}
}

// TestSDKVersionLifecycleEtagPrecondition proves the enable/disable/destroy
// verbs honor an optional etag precondition: a stale etag is rejected 400
// FAILED_PRECONDITION and leaves the version's state unchanged, the current etag
// succeeds and mints a fresh one, and an omitted etag always succeeds (audit:
// version lifecycle etag optimistic concurrency).
func TestSDKVersionLifecycleEtagPrecondition(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "etag-lifecycle")

	v1, err := svc.Projects.Secrets.AddVersion(name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("secret")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("AddVersion: %v", err)
	}

	if v1.Etag == "" {
		t.Fatal("version Etag empty, want an opaque tag")
	}

	// A stale etag is rejected 400 FAILED_PRECONDITION and must not apply the
	// transition.
	_, err = svc.Projects.Secrets.Versions.Disable(v1.Name,
		&sm.DisableSecretVersionRequest{Etag: "stale-etag"}).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("Disable(stale etag): got %v, want 400 FAILED_PRECONDITION", err)
	}

	meta, err := svc.Projects.Secrets.Versions.Get(v1.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if meta.State != "ENABLED" {
		t.Fatalf("state after rejected Disable = %q, want ENABLED (unchanged)", meta.State)
	}

	// The matching current etag succeeds and mints a fresh etag.
	dis, err := svc.Projects.Secrets.Versions.Disable(v1.Name,
		&sm.DisableSecretVersionRequest{Etag: v1.Etag}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Disable(matching etag): %v", err)
	}

	if dis.State != "DISABLED" {
		t.Fatalf("state after Disable = %q, want DISABLED", dis.State)
	}

	if dis.Etag == v1.Etag {
		t.Fatal("etag unchanged after a successful Disable, want a fresh etag")
	}

	// An omitted etag always succeeds, regardless of the version's current one.
	en, err := svc.Projects.Secrets.Versions.Enable(v1.Name, &sm.EnableSecretVersionRequest{}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Enable(no etag): %v", err)
	}

	if en.State != "ENABLED" {
		t.Fatalf("state after Enable = %q, want ENABLED", en.State)
	}
}

// TestSDKVersionLifecycleEmptyBody proves the enable/disable/destroy verbs
// succeed on a truly zero-byte request body (http.NoBody), not just the "{}"
// google-api-go-client always marshals for a zero-value request struct. Etag
// is optional, and a raw HTTP client that never writes a body must still
// reach the driver rather than 400 on an empty-body JSON decode.
func TestSDKVersionLifecycleEmptyBody(t *testing.T) {
	svc, baseURL := newSMServiceRaw(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "raw-empty-body")

	v1, err := svc.Projects.Secrets.AddVersion(name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("secret")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("AddVersion: %v", err)
	}

	rawPost := func(verb string) *http.Response {
		t.Helper()

		resp, perr := http.Post(baseURL+"/v1/"+v1.Name+":"+verb, "application/json", http.NoBody)
		if perr != nil {
			t.Fatalf("raw POST %s: %v", verb, perr)
		}

		t.Cleanup(func() { resp.Body.Close() })

		return resp
	}

	if resp := rawPost("disable"); resp.StatusCode != http.StatusOK {
		t.Fatalf("raw empty-body Disable: status = %d, want 200", resp.StatusCode)
	}

	meta, err := svc.Projects.Secrets.Versions.Get(v1.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if meta.State != "DISABLED" {
		t.Fatalf("state after raw empty-body Disable = %q, want DISABLED", meta.State)
	}

	if resp := rawPost("enable"); resp.StatusCode != http.StatusOK {
		t.Fatalf("raw empty-body Enable: status = %d, want 200", resp.StatusCode)
	}

	meta, err = svc.Projects.Secrets.Versions.Get(v1.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if meta.State != "ENABLED" {
		t.Fatalf("state after raw empty-body Enable = %q, want ENABLED", meta.State)
	}

	if resp := rawPost("destroy"); resp.StatusCode != http.StatusOK {
		t.Fatalf("raw empty-body Destroy: status = %d, want 200", resp.StatusCode)
	}

	meta, err = svc.Projects.Secrets.Versions.Get(v1.Name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if meta.State != "DESTROYED" {
		t.Fatalf("state after raw empty-body Destroy = %q, want DESTROYED", meta.State)
	}
}

// TestSDKDeleteThenRecreateSameID proves GCP secrets.delete is a permanent hard
// delete: Get 404s afterwards and the same secretId is creatable again with no
// ALREADY_EXISTS (no recovery window).
func TestSDKDeleteThenRecreateSameID(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "reborn")

	if _, err := svc.Projects.Secrets.Delete(name).Context(ctx).Do(); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	var gerr *googleapi.Error
	if _, err := svc.Projects.Secrets.Get(name).Context(ctx).Do(); !errors.As(err, &gerr) || gerr.Code != 404 {
		t.Fatalf("Get after Delete: got %v, want 404 NOT_FOUND", err)
	}

	// Same secretId re-creates cleanly.
	if _, err := svc.Projects.Secrets.Create(testParent, &sm.Secret{
		Replication: &sm.Replication{Automatic: &sm.Automatic{}},
	}).SecretId("reborn").Context(ctx).Do(); err != nil {
		t.Fatalf("Create(reborn) after Delete: %v", err)
	}
}

// TestSDKSecretPatch proves secrets.patch updates labels (audit: Secrets.patch).
func TestSDKSecretPatch(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "patch-me")

	updated, err := svc.Projects.Secrets.Patch(name, &sm.Secret{
		Labels: map[string]string{"team": "platform", "env": "prod"},
	}).UpdateMask("labels").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if updated.Labels["team"] != "platform" || updated.Labels["env"] != "prod" {
		t.Fatalf("labels = %v, want team=platform env=prod", updated.Labels)
	}

	got, err := svc.Projects.Secrets.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Labels["team"] != "platform" {
		t.Fatalf("persisted labels = %v, want team=platform", got.Labels)
	}
}

// TestSDKSecretPatchEtagPrecondition proves secrets.patch honors an optional
// etag precondition, independent of the update mask (audit: Secrets.patch
// etag optimistic concurrency).
func TestSDKSecretPatchEtagPrecondition(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "etag-patch")

	got, err := svc.Projects.Secrets.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	_, err = svc.Projects.Secrets.Patch(name, &sm.Secret{
		Labels: map[string]string{"team": "platform"},
		Etag:   "stale-etag",
	}).UpdateMask("labels").Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != 400 {
		t.Fatalf("Patch(stale etag): got %v, want 400 FAILED_PRECONDITION", err)
	}

	unchanged, err := svc.Projects.Secrets.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get after rejected Patch: %v", err)
	}

	if len(unchanged.Labels) != 0 {
		t.Fatalf("labels after rejected Patch = %v, want unchanged (empty)", unchanged.Labels)
	}

	updated, err := svc.Projects.Secrets.Patch(name, &sm.Secret{
		Labels: map[string]string{"team": "platform"},
		Etag:   got.Etag,
	}).UpdateMask("labels").Context(ctx).Do()
	if err != nil {
		t.Fatalf("Patch(matching etag): %v", err)
	}

	if updated.Labels["team"] != "platform" {
		t.Fatalf("labels = %v, want team=platform", updated.Labels)
	}
}

// TestSDKSecretIAM proves getIamPolicy/setIamPolicy/testIamPermissions round-
// trip (audit: Secrets IAM).
func TestSDKSecretIAM(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "iam-me")

	// getIamPolicy on an existing secret with no policy returns an empty policy.
	empty, err := svc.Projects.Secrets.GetIamPolicy(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("GetIamPolicy(empty): %v", err)
	}

	if len(empty.Bindings) != 0 {
		t.Fatalf("empty policy has %d bindings, want 0", len(empty.Bindings))
	}

	set, err := svc.Projects.Secrets.SetIamPolicy(name, &sm.SetIamPolicyRequest{
		Policy: &sm.Policy{
			Bindings: []*sm.Binding{{
				Role:    "roles/secretmanager.secretAccessor",
				Members: []string{"user:alice@example.com"},
			}},
		},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("SetIamPolicy: %v", err)
	}

	if len(set.Bindings) != 1 || set.Bindings[0].Members[0] != "user:alice@example.com" {
		t.Fatalf("set policy = %+v, want alice binding", set.Bindings)
	}

	got, err := svc.Projects.Secrets.GetIamPolicy(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("GetIamPolicy: %v", err)
	}

	if len(got.Bindings) != 1 || got.Bindings[0].Role != "roles/secretmanager.secretAccessor" {
		t.Fatalf("round-tripped policy = %+v, want accessor binding", got.Bindings)
	}

	tip, err := svc.Projects.Secrets.TestIamPermissions(name, &sm.TestIamPermissionsRequest{
		Permissions: []string{"secretmanager.versions.access"},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("TestIamPermissions: %v", err)
	}

	if len(tip.Permissions) != 1 || tip.Permissions[0] != "secretmanager.versions.access" {
		t.Fatalf("granted = %v, want the requested permission", tip.Permissions)
	}
}

func TestSDKSecretIAMCondition(t *testing.T) {
	svc := newSMService(t)
	name := mustCreateSecret(t, svc, "iam-condition")
	secrets := svc.Projects.Secrets
	initial, err := secrets.GetIamPolicy(name).OptionsRequestedPolicyVersion(3).Do()
	require.NoError(t, err)

	condition := &sm.Expr{
		Title: "temporary", Description: "expires in 2030", Location: "policy.cel",
		Expression: "request.time < timestamp('2030-01-01T00:00:00Z')",
	}
	policy := &sm.Policy{Etag: initial.Etag, Bindings: []*sm.Binding{{
		Role: "roles/viewer", Members: []string{"user:alice@example.com"}, Condition: condition,
	}}}
	req := &sm.SetIamPolicyRequest{Policy: policy}

	for _, version := range []int64{0, 1} {
		policy.Version = version
		_, err = secrets.SetIamPolicy(name, req).Do()
		requireSMError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT",
			fmt.Sprintf("policy version %d cannot contain the conditional binding for role roles/viewer; use version 3", version))
	}

	policy.Version = 3
	set, err := secrets.SetIamPolicy(name, req).Do()
	require.NoError(t, err)
	for _, call := range []*sm.ProjectsSecretsGetIamPolicyCall{
		secrets.GetIamPolicy(name), secrets.GetIamPolicy(name).OptionsRequestedPolicyVersion(1),
	} {
		legacy, err := call.Do()
		require.NoError(t, err)
		require.Equal(t, int64(1), legacy.Version)
		require.Equal(t, set.Etag, legacy.Etag)
		require.Len(t, legacy.Bindings, 1)
		require.Nil(t, legacy.Bindings[0].Condition)
		require.Regexp(t, "^roles/viewer_withcond_[0-9a-f]+$", legacy.Bindings[0].Role)
		require.Equal(t, set.Bindings[0].Members, legacy.Bindings[0].Members)
	}
	_, err = secrets.GetIamPolicy(name).OptionsRequestedPolicyVersion(2).Do()
	requireSMError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid policy version 2")
	got, err := secrets.GetIamPolicy(name).OptionsRequestedPolicyVersion(3).Do()
	require.NoError(t, err)

	for _, result := range []*sm.Policy{set, got} {
		require.Equal(t, int64(3), result.Version)
		require.Len(t, result.Bindings, 1)
		require.Equal(t, condition, result.Bindings[0].Condition)
	}
}

// TestSDKSecretIAMStaleEtag: a setIamPolicy carrying an etag the policy has
// moved past is 409 ABORTED, the read-modify-write guard (T4-13).
func TestSDKSecretIAMStaleEtag(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "iam-etag")

	read, err := svc.Projects.Secrets.GetIamPolicy(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("GetIamPolicy: %v", err)
	}

	bind := []*sm.Binding{{Role: "roles/secretmanager.secretAccessor", Members: []string{"user:a@example.com"}}}

	if _, err = svc.Projects.Secrets.SetIamPolicy(name, &sm.SetIamPolicyRequest{
		Policy: &sm.Policy{Bindings: bind, Etag: read.Etag},
	}).Context(ctx).Do(); err != nil {
		t.Fatalf("SetIamPolicy: %v", err)
	}

	_, err = svc.Projects.Secrets.SetIamPolicy(name, &sm.SetIamPolicyRequest{
		Policy: &sm.Policy{Etag: read.Etag},
	}).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusConflict || !strings.Contains(string(gerr.Body), "ABORTED") {
		t.Fatalf("stale etag: want 409 ABORTED, got %v", err)
	}
}

// TestSDKSecretListPagination proves pageSize/pageToken page the secrets list
// (audit: Secrets.list pagination).
func TestSDKSecretListPagination(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()

	const total = 6
	for i := 0; i < total; i++ {
		mustCreateSecret(t, svc, fmt.Sprintf("paged-%d", i))
	}

	first, err := svc.Projects.Secrets.List(testParent).PageSize(2).Context(ctx).Do()
	if err != nil {
		t.Fatalf("List(page 1): %v", err)
	}

	if len(first.Secrets) != 2 {
		t.Fatalf("page 1 = %d secrets, want 2", len(first.Secrets))
	}

	if first.NextPageToken == "" {
		t.Fatal("page 1 NextPageToken empty, want a continuation token")
	}

	// Walk every page and count the distinct secrets returned.
	seen := map[string]bool{}
	token := ""

	for {
		page, err := svc.Projects.Secrets.List(testParent).PageSize(2).PageToken(token).Context(ctx).Do()
		if err != nil {
			t.Fatalf("List(page token=%q): %v", token, err)
		}

		if len(page.Secrets) > 2 {
			t.Fatalf("page returned %d secrets, want <= pageSize 2", len(page.Secrets))
		}

		for _, s := range page.Secrets {
			seen[s.Name] = true
		}

		if page.NextPageToken == "" {
			break
		}

		token = page.NextPageToken
	}

	if len(seen) != total {
		t.Fatalf("paged through %d distinct secrets, want %d", len(seen), total)
	}
}

// TestSDKVersionFields proves versions carry etag and replicationStatus, and a
// live version has no destroyTime (audit: Secret/SecretVersion fields).
func TestSDKVersionFields(t *testing.T) {
	svc := newSMService(t)
	ctx := context.Background()
	name := mustCreateSecret(t, svc, "fields")

	v1, err := svc.Projects.Secrets.AddVersion(name, &sm.AddSecretVersionRequest{
		Payload: &sm.SecretPayload{Data: encode("x")},
	}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("AddVersion: %v", err)
	}

	if v1.Etag == "" {
		t.Fatal("version Etag empty, want an opaque tag")
	}

	if v1.ReplicationStatus == nil || v1.ReplicationStatus.Automatic == nil {
		t.Fatalf("replicationStatus = %+v, want automatic", v1.ReplicationStatus)
	}

	if v1.DestroyTime != "" {
		t.Fatalf("DestroyTime = %q on a live version, want empty", v1.DestroyTime)
	}

	sec, err := svc.Projects.Secrets.Get(name).Context(ctx).Do()
	if err != nil {
		t.Fatalf("Get secret: %v", err)
	}

	if sec.Etag == "" {
		t.Fatal("secret Etag empty, want an opaque tag")
	}
}

func TestSDKSecretIAMPolicyValidation(t *testing.T) {
	svc := newSMService(t)
	name := mustCreateSecret(t, svc, "invalid-policy")
	for _, tc := range []struct {
		version       int64
		role, message string
	}{
		{2, "roles/viewer", "invalid policy version 2"},
		{4, "roles/viewer", "invalid policy version 4"},
		{1, "", `invalid role ""`},
		{1, "viewer", `invalid role "viewer"`},
	} {
		_, err := svc.Projects.Secrets.SetIamPolicy(name, &sm.SetIamPolicyRequest{Policy: &sm.Policy{
			Version: tc.version, Bindings: []*sm.Binding{{Role: tc.role, Members: []string{"user:a@example.com"}}},
		}}).Do()
		requireSMError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT", tc.message)
	}
	got, err := svc.Projects.Secrets.GetIamPolicy(name).Do()
	require.NoError(t, err)
	require.Empty(t, got.Bindings)
}

func TestSDKSecretNotFoundNamesTheResource(t *testing.T) {
	svc := newSMService(t)
	for _, name := range []string{"projects/p/secrets/x", "projects/p/locations/us-central1/secrets/x"} {
		want := "Secret [" + name + "] not found."
		_, err := svc.Projects.Secrets.Get(name).Do()
		requireSMError(t, err, http.StatusNotFound, "NOT_FOUND", want)
		_, err = svc.Projects.Secrets.GetIamPolicy(name).Do()
		requireSMError(t, err, http.StatusNotFound, "NOT_FOUND", want)
		_, err = svc.Projects.Secrets.SetIamPolicy(name, &sm.SetIamPolicyRequest{Policy: &sm.Policy{Version: 1}}).Do()
		requireSMError(t, err, http.StatusNotFound, "NOT_FOUND", want)
		_, err = svc.Projects.Secrets.TestIamPermissions(name, &sm.TestIamPermissionsRequest{
			Permissions: []string{"secretmanager.versions.access"},
		}).Do()
		requireSMError(t, err, http.StatusNotFound, "NOT_FOUND", want)
	}
}
