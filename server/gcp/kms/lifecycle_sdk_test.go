package kms_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/cloudkms/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const (
	testLocationParent = "projects/demo/locations/us-central1"
	testKeyRingID      = "app-keys"
	testKeyRingName    = testLocationParent + "/keyRings/" + testKeyRingID
)

// newKMSService starts the GCP wire server (which always registers Cloud KMS)
// and returns a real cloudkms/v1 REST client pointed at it, plus the fixed
// clock its timestamps derive from.
func newKMSService(t *testing.T) (*cloudkms.Service, time.Time) {
	t.Helper()

	base := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	srv := gcpserver.New(gcpserver.Drivers{Clock: config.NewFakeClock(base)})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := cloudkms.NewService(context.Background(),
		option.WithEndpoint(ts.URL),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("cloudkms.NewService: %v", err)
	}

	return svc, base
}

func mustKeyRing(t *testing.T, svc *cloudkms.Service) {
	t.Helper()

	_, err := svc.Projects.Locations.KeyRings.
		Create(testLocationParent, &cloudkms.KeyRing{}).
		KeyRingId(testKeyRingID).Do()
	if err != nil {
		t.Fatalf("KeyRings.Create: %v", err)
	}
}

func TestKMSKeyRingLifecycle(t *testing.T) {
	svc, _ := newKMSService(t)

	kr, err := svc.Projects.Locations.KeyRings.
		Create(testLocationParent, &cloudkms.KeyRing{}).
		KeyRingId(testKeyRingID).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if kr.Name != testKeyRingName {
		t.Fatalf("name = %q, want %q", kr.Name, testKeyRingName)
	}

	if kr.CreateTime == "" {
		t.Fatal("createTime is empty")
	}

	got, err := svc.Projects.Locations.KeyRings.Get(testKeyRingName).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Name != testKeyRingName {
		t.Fatalf("Get name = %q", got.Name)
	}

	list, err := svc.Projects.Locations.KeyRings.List(testLocationParent).Do()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	if len(list.KeyRings) != 1 || list.KeyRings[0].Name != testKeyRingName {
		t.Fatalf("List = %+v", list.KeyRings)
	}

	// Duplicate create is 409 ALREADY_EXISTS.
	_, err = svc.Projects.Locations.KeyRings.
		Create(testLocationParent, &cloudkms.KeyRing{}).KeyRingId(testKeyRingID).Do()
	assertAPICode(t, err, 409)
}

func TestKMSCryptoKeyAutoPrimaryVersionAndRoundTrip(t *testing.T) {
	svc, base := newKMSService(t)
	mustKeyRing(t, svc)

	ck, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			Purpose:          "ENCRYPT_DECRYPT",
			RotationPeriod:   "7776000s",
			NextRotationTime: base.Add(90 * 24 * time.Hour).Format(time.RFC3339),
			Labels:           map[string]string{"env": "prod"},
			VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{
				Algorithm:       "GOOGLE_SYMMETRIC_ENCRYPTION",
				ProtectionLevel: "SOFTWARE",
			},
		}).CryptoKeyId("data-key").Do()
	if err != nil {
		t.Fatalf("CryptoKeys.Create: %v", err)
	}

	wantName := testKeyRingName + "/cryptoKeys/data-key"
	if ck.Name != wantName {
		t.Fatalf("name = %q, want %q", ck.Name, wantName)
	}

	if ck.Purpose != "ENCRYPT_DECRYPT" {
		t.Fatalf("purpose = %q", ck.Purpose)
	}

	if ck.RotationPeriod != "7776000s" {
		t.Fatalf("rotationPeriod = %q", ck.RotationPeriod)
	}

	if ck.VersionTemplate == nil || ck.VersionTemplate.Algorithm != "GOOGLE_SYMMETRIC_ENCRYPTION" ||
		ck.VersionTemplate.ProtectionLevel != "SOFTWARE" {
		t.Fatalf("versionTemplate = %+v", ck.VersionTemplate)
	}

	// The #1 Terraform-drift guard: an initial primary version exists in ENABLED.
	if ck.Primary == nil {
		t.Fatal("primary version was not auto-created")
	}

	if ck.Primary.State != "ENABLED" {
		t.Fatalf("primary state = %q, want ENABLED", ck.Primary.State)
	}

	if ck.Primary.Name != wantName+"/cryptoKeyVersions/1" {
		t.Fatalf("primary name = %q", ck.Primary.Name)
	}

	if ck.DestroyScheduledDuration != "86400s" {
		t.Fatalf("destroyScheduledDuration = %q, want default 86400s", ck.DestroyScheduledDuration)
	}

	// Round-trip the whole resource through Get.
	got, err := svc.Projects.Locations.KeyRings.CryptoKeys.Get(wantName).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Labels["env"] != "prod" || got.NextRotationTime == "" || got.Primary == nil {
		t.Fatalf("round-trip lost fields: %+v", got)
	}
}

func TestKMSCryptoKeyDefaultsSymmetricVersionTemplate(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	// A symmetric ENCRYPT_DECRYPT key created without a versionTemplate must not
	// be rejected: real Cloud KMS (and the google_kms_crypto_key resource) default
	// the algorithm to GOOGLE_SYMMETRIC_ENCRYPTION and protectionLevel to SOFTWARE.
	ck, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			Purpose: "ENCRYPT_DECRYPT",
		}).CryptoKeyId("default-sym").Do()
	if err != nil {
		t.Fatalf("CryptoKeys.Create without versionTemplate: %v", err)
	}

	if ck.VersionTemplate == nil ||
		ck.VersionTemplate.Algorithm != "GOOGLE_SYMMETRIC_ENCRYPTION" ||
		ck.VersionTemplate.ProtectionLevel != "SOFTWARE" {
		t.Fatalf("defaulted versionTemplate = %+v", ck.VersionTemplate)
	}

	// The auto-created primary version uses the defaulted algorithm.
	if ck.Primary == nil || ck.Primary.Algorithm != "GOOGLE_SYMMETRIC_ENCRYPTION" {
		t.Fatalf("primary version = %+v", ck.Primary)
	}

	// A non-symmetric purpose still requires an explicit algorithm.
	_, err = svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			Purpose: "ASYMMETRIC_SIGN",
		}).CryptoKeyId("needs-algo").Do()
	if err == nil {
		t.Fatal("ASYMMETRIC_SIGN without versionTemplate = nil error, want required-algorithm")
	}
}

func TestKMSListVersionsToleratesDoubledV1Prefix(t *testing.T) {
	// terraform-provider-google's crypto-key delete lists versions at a doubled
	// ".../v1/v1/..." path when the KMS endpoint is overridden. Model that raw
	// request and assert the handler resolves it (200) rather than 501/404, so a
	// real `terraform destroy` of a crypto key completes.
	base := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	srv := gcpserver.New(gcpserver.Drivers{Clock: config.NewFakeClock(base)})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	svc, err := cloudkms.NewService(context.Background(),
		option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatalf("cloudkms.NewService: %v", err)
	}

	if _, err := svc.Projects.Locations.KeyRings.
		Create(testLocationParent, &cloudkms.KeyRing{}).KeyRingId(testKeyRingID).Do(); err != nil {
		t.Fatalf("KeyRings.Create: %v", err)
	}

	if _, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).
		CryptoKeyId("dk").Do(); err != nil {
		t.Fatalf("CryptoKeys.Create: %v", err)
	}

	doubled := ts.URL + "/v1/v1/" + testKeyRingName + "/cryptoKeys/dk/cryptoKeyVersions"

	resp, err := http.Get(doubled) //nolint:noctx // test request
	if err != nil {
		t.Fatalf("GET doubled path: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("doubled-prefix list status = %d, want 200", resp.StatusCode)
	}
}

func TestKMSSkipInitialVersionCreation(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	ck, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			Purpose: "ASYMMETRIC_SIGN",
			VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{
				Algorithm: "EC_SIGN_P256_SHA256",
			},
		}).CryptoKeyId("no-initial").SkipInitialVersionCreation(true).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if ck.Primary != nil {
		t.Fatalf("primary = %+v, want nil with skipInitialVersionCreation", ck.Primary)
	}

	vers, err := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions.
		List(ck.Name).Do()
	if err != nil {
		t.Fatalf("Versions.List: %v", err)
	}

	if len(vers.CryptoKeyVersions) != 0 {
		t.Fatalf("versions = %+v, want none", vers.CryptoKeyVersions)
	}
}

func TestKMSVersionCreateDestroyRestore(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	ckName := testKeyRingName + "/cryptoKeys/rotating"

	_, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			Purpose:         "ENCRYPT_DECRYPT",
			VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{Algorithm: "GOOGLE_SYMMETRIC_ENCRYPTION"},
		}).CryptoKeyId("rotating").Do()
	if err != nil {
		t.Fatalf("CryptoKeys.Create: %v", err)
	}

	v2, err := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions.
		Create(ckName, &cloudkms.CryptoKeyVersion{}).Do()
	if err != nil {
		t.Fatalf("Versions.Create: %v", err)
	}

	if v2.State != "ENABLED" || v2.Name != ckName+"/cryptoKeyVersions/2" {
		t.Fatalf("v2 = %+v", v2)
	}

	// Promote v2 to primary.
	ck, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		UpdatePrimaryVersion(ckName, &cloudkms.UpdateCryptoKeyPrimaryVersionRequest{
			CryptoKeyVersionId: "2",
		}).Do()
	if err != nil {
		t.Fatalf("UpdatePrimaryVersion: %v", err)
	}

	if ck.Primary == nil || ck.Primary.Name != v2.Name {
		t.Fatalf("primary = %+v, want v2", ck.Primary)
	}

	// Terraform destroy path: :destroy schedules destruction, does not delete.
	destroyed, err := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions.
		Destroy(v2.Name, &cloudkms.DestroyCryptoKeyVersionRequest{}).Do()
	if err != nil {
		t.Fatalf("Destroy: %v", err)
	}

	if destroyed.State != "DESTROY_SCHEDULED" || destroyed.DestroyTime == "" {
		t.Fatalf("destroyed = %+v, want DESTROY_SCHEDULED with destroyTime", destroyed)
	}

	// The version (and its key) still exist after :destroy.
	if _, err := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions.Get(v2.Name).Do(); err != nil {
		t.Fatalf("Get after destroy: %v", err)
	}

	restored, err := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions.
		Restore(v2.Name, &cloudkms.RestoreCryptoKeyVersionRequest{}).Do()
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if restored.State != "DISABLED" || restored.DestroyTime != "" {
		t.Fatalf("restored = %+v, want DISABLED with no destroyTime", restored)
	}
}

func TestKMSVersionPatchEnableDisable(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	ck, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			Purpose:         "ENCRYPT_DECRYPT",
			VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{Algorithm: "GOOGLE_SYMMETRIC_ENCRYPTION"},
		}).CryptoKeyId("togglable").Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	vName := ck.Primary.Name

	disabled, err := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions.
		Patch(vName, &cloudkms.CryptoKeyVersion{State: "DISABLED"}).UpdateMask("state").Do()
	if err != nil {
		t.Fatalf("Patch disable: %v", err)
	}

	if disabled.State != "DISABLED" {
		t.Fatalf("state = %q, want DISABLED", disabled.State)
	}

	enabled, err := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions.
		Patch(vName, &cloudkms.CryptoKeyVersion{State: "ENABLED"}).UpdateMask("state").Do()
	if err != nil {
		t.Fatalf("Patch enable: %v", err)
	}

	if enabled.State != "ENABLED" {
		t.Fatalf("state = %q, want ENABLED", enabled.State)
	}
}

func TestKMSCryptoKeyPatchLabelsAndRotation(t *testing.T) {
	svc, base := newKMSService(t)
	mustKeyRing(t, svc)

	ckName := testKeyRingName + "/cryptoKeys/patchme"

	_, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			Purpose:          "ENCRYPT_DECRYPT",
			RotationPeriod:   "7776000s",
			NextRotationTime: base.Add(90 * 24 * time.Hour).Format(time.RFC3339),
			VersionTemplate:  &cloudkms.CryptoKeyVersionTemplate{Algorithm: "GOOGLE_SYMMETRIC_ENCRYPTION"},
		}).CryptoKeyId("patchme").Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	patched, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Patch(ckName, &cloudkms.CryptoKey{
			Labels:         map[string]string{"team": "sec"},
			RotationPeriod: "2592000s",
		}).UpdateMask("labels,rotationPeriod").Do()
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if patched.Labels["team"] != "sec" {
		t.Fatalf("labels = %+v", patched.Labels)
	}

	if patched.RotationPeriod != "2592000s" {
		t.Fatalf("rotationPeriod = %q, want 2592000s", patched.RotationPeriod)
	}
}

func TestKMSCryptoKeyValidation(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	// Missing purpose -> 400.
	_, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{
			VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{Algorithm: "GOOGLE_SYMMETRIC_ENCRYPTION"},
		}).CryptoKeyId("no-purpose").Do()
	assertAPICode(t, err, 400)

	// A non-symmetric purpose without versionTemplate.algorithm -> 400. (A
	// symmetric ENCRYPT_DECRYPT key defaults the algorithm instead; see
	// TestKMSCryptoKeyDefaultsSymmetricVersionTemplate.)
	_, err = svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ASYMMETRIC_SIGN"}).
		CryptoKeyId("no-algo").Do()
	assertAPICode(t, err, 400)

	// Get on a missing key ring -> 404.
	_, err = svc.Projects.Locations.KeyRings.Get(testLocationParent + "/keyRings/nope").Do()
	assertAPICode(t, err, 404)
}

func TestKMSIAMPolicyRoundTrip(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	// getIamPolicy on an unset resource returns an empty, etagged policy.
	pol, err := svc.Projects.Locations.KeyRings.GetIamPolicy(testKeyRingName).Do()
	if err != nil {
		t.Fatalf("GetIamPolicy: %v", err)
	}

	if pol.Etag == "" {
		t.Fatal("initial policy has no etag")
	}

	set, err := svc.Projects.Locations.KeyRings.SetIamPolicy(testKeyRingName, &cloudkms.SetIamPolicyRequest{
		Policy: &cloudkms.Policy{
			Etag: pol.Etag,
			Bindings: []*cloudkms.Binding{{
				Role:    "roles/cloudkms.cryptoKeyEncrypterDecrypter",
				Members: []string{"user:alice@example.com"},
			}},
		},
	}).Do()
	if err != nil {
		t.Fatalf("SetIamPolicy: %v", err)
	}

	if len(set.Bindings) != 1 || set.Bindings[0].Members[0] != "user:alice@example.com" {
		t.Fatalf("set policy = %+v", set.Bindings)
	}

	// Stale etag is rejected (read-modify-write contract).
	_, err = svc.Projects.Locations.KeyRings.SetIamPolicy(testKeyRingName, &cloudkms.SetIamPolicyRequest{
		Policy: &cloudkms.Policy{Etag: pol.Etag},
	}).Do()
	assertAPICode(t, err, 409)

	// A set with no etag is a blind overwrite, even over a stored policy (T4-14).
	blind, err := svc.Projects.Locations.KeyRings.SetIamPolicy(testKeyRingName, &cloudkms.SetIamPolicyRequest{
		Policy: &cloudkms.Policy{Bindings: []*cloudkms.Binding{{
			Role:    "roles/cloudkms.viewer",
			Members: []string{"user:bob@example.com"},
		}}},
	}).Do()
	if err != nil {
		t.Fatalf("blind SetIamPolicy: %v", err)
	}

	if blind.Etag == set.Etag || len(blind.Bindings) != 1 || blind.Bindings[0].Role != "roles/cloudkms.viewer" {
		t.Fatalf("blind set = %+v, want bob's binding under a new etag", blind)
	}

	test, err := svc.Projects.Locations.KeyRings.TestIamPermissions(testKeyRingName,
		&cloudkms.TestIamPermissionsRequest{Permissions: []string{"cloudkms.cryptoKeyVersions.useToEncrypt"}}).Do()
	if err != nil {
		t.Fatalf("TestIamPermissions: %v", err)
	}

	if len(test.Permissions) != 1 {
		t.Fatalf("permissions = %+v", test.Permissions)
	}
}

// assertAPICode asserts err is a googleapi.Error with the given HTTP code.
func assertAPICode(t *testing.T, err error, want int) {
	t.Helper()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) {
		t.Fatalf("error = %v, want *googleapi.Error with code %d", err, want)
	}

	if gerr.Code != want {
		t.Fatalf("code = %d, want %d (err %v)", gerr.Code, want, err)
	}
}

func TestKMSKeyRingIDValidation(t *testing.T) {
	svc, _ := newKMSService(t)

	invalid := []string{"bad id", "bad.id", "bad/id", "bad$id", strings.Repeat("a", 64)}
	for _, id := range invalid {
		_, err := svc.Projects.Locations.KeyRings.
			Create(testLocationParent, &cloudkms.KeyRing{}).KeyRingId(id).Do()
		assertAPICode(t, err, http.StatusBadRequest)
	}

	valid := []string{"a", "Ring_1-b", strings.Repeat("a", 63)}
	for _, id := range valid {
		if _, err := svc.Projects.Locations.KeyRings.
			Create(testLocationParent, &cloudkms.KeyRing{}).KeyRingId(id).Do(); err != nil {
			t.Fatalf("KeyRings.Create(%q): %v", id, err)
		}
	}
}

func TestKMSCryptoKeyIDValidation(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	invalid := []string{"bad id", "bad.id", strings.Repeat("a", 64)}
	for _, id := range invalid {
		_, err := svc.Projects.Locations.KeyRings.CryptoKeys.
			Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).CryptoKeyId(id).Do()
		assertAPICode(t, err, http.StatusBadRequest)
	}

	if _, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).CryptoKeyId("Key_1-a").Do(); err != nil {
		t.Fatalf("CryptoKeys.Create valid id: %v", err)
	}
}

// cryptoKeyWith returns a valid symmetric key body changed by edit.
func cryptoKeyWith(edit func(*cloudkms.CryptoKey)) *cloudkms.CryptoKey {
	ck := &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}
	edit(ck)

	return ck
}

func TestKMSCryptoKeyFieldValidation(t *testing.T) {
	svc, base := newKMSService(t)
	mustKeyRing(t, svc)

	keys := svc.Projects.Locations.KeyRings.CryptoKeys
	next := base.Add(48 * time.Hour).Format(time.RFC3339)
	rotation := func(period, next string) func(*cloudkms.CryptoKey) {
		return func(ck *cloudkms.CryptoKey) { ck.RotationPeriod, ck.NextRotationTime = period, next }
	}
	destroy := func(d string, importOnly bool) func(*cloudkms.CryptoKey) {
		return func(ck *cloudkms.CryptoKey) { ck.DestroyScheduledDuration, ck.ImportOnly = d, importOnly }
	}
	label := func(k, v string) func(*cloudkms.CryptoKey) {
		return func(ck *cloudkms.CryptoKey) { ck.Labels = map[string]string{k: v} }
	}
	signing := func(period, next string) func(*cloudkms.CryptoKey) {
		return func(ck *cloudkms.CryptoKey) {
			rotation(period, next)(ck)
			ck.Purpose = "ASYMMETRIC_SIGN"
			ck.VersionTemplate = &cloudkms.CryptoKeyVersionTemplate{Algorithm: "EC_SIGN_P256_SHA256"}
		}
	}

	manyLabels := map[string]string{}
	for i := range 65 {
		manyLabels["k"+strconv.Itoa(i)] = ""
	}

	invalid := []struct {
		id, field string
		edit      func(*cloudkms.CryptoKey)
	}{
		{"period-nan", "rotationPeriod", rotation("NaNs", next)},
		{"period-inf", "rotationPeriod", rotation("Infs", next)},
		{"period-negative", "rotationPeriod", rotation("-86400s", next)},
		{"period-short", "rotationPeriod", rotation("86399s", next)},
		{"period-long", "rotationPeriod", rotation("3153600001s", next)},
		{"period-overflow", "rotationPeriod", rotation("99999999999999999999s", next)},
		{"period-signing", "rotationPeriod", signing("86400s", next)},
		{"next-signing", "nextRotationTime", signing("", next)},
		{"next-bogus", "nextRotationTime", rotation("86400s", "tomorrow")},
		{"next-past", "nextRotationTime", rotation("86400s", base.Add(-time.Hour).Format(time.RFC3339))},
		{"destroy-nan", "destroyScheduledDuration", destroy("NaNs", false)},
		{"destroy-short", "destroyScheduledDuration", destroy("3600s", false)},
		{"destroy-long", "destroyScheduledDuration", destroy("10368001s", false)},
		{"destroy-import-negative", "destroyScheduledDuration", destroy("-1s", true)},
		{"label-key", "UPPER CASE!", label("UPPER CASE!", "ok")},
		{"label-key-digit", "1st", label("1st", "ok")},
		{"label-value", "bad value!", label("env", "bad value!")},
		{"label-value-long", "env", label("env", strings.Repeat("a", 64))},
		{"label-count", "64 labels", func(ck *cloudkms.CryptoKey) { ck.Labels = manyLabels }},
	}
	for _, tc := range invalid {
		t.Run(tc.id, func(t *testing.T) {
			_, err := keys.Create(testKeyRingName, cryptoKeyWith(tc.edit)).CryptoKeyId(tc.id).Do()
			wantStatus(t, err, "INVALID_ARGUMENT", tc.field)
		})
	}

	valid := []struct {
		id   string
		edit func(*cloudkms.CryptoKey)
	}{
		{"period-min", rotation("86400s", next)},
		{"period-max", rotation("3153600000s", next)},
		{"period-fraction", rotation("86400.5s", next)},
		{"next-only", rotation("", next)},
		{"destroy-min", destroy("86400s", false)},
		{"destroy-max", destroy("10368000s", false)},
		{"destroy-import-zero", destroy("0s", true)},
		{"label-empty-value", label("env", "")},
		{"label-international", label("größe", "東京_1-a")},
	}
	for _, tc := range valid {
		t.Run(tc.id, func(t *testing.T) {
			if _, err := keys.Create(testKeyRingName, cryptoKeyWith(tc.edit)).CryptoKeyId(tc.id).Do(); err != nil {
				t.Fatalf("Create: %v", err)
			}
		})
	}
}

func TestKMSCryptoKeyPatchValidation(t *testing.T) {
	svc, base := newKMSService(t)
	mustKeyRing(t, svc)

	keys := svc.Projects.Locations.KeyRings.CryptoKeys
	next := base.Add(48 * time.Hour).Format(time.RFC3339)
	symName, signName := testKeyRingName+"/cryptoKeys/sym", testKeyRingName+"/cryptoKeys/sign"

	for id, body := range map[string]*cloudkms.CryptoKey{
		"sym": {Purpose: "ENCRYPT_DECRYPT", RotationPeriod: "86400s", NextRotationTime: next, Labels: map[string]string{"env": "dev"}},
		"sign": {Purpose: "ASYMMETRIC_SIGN",
			VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{Algorithm: "EC_SIGN_P256_SHA256"}},
	} {
		if _, err := keys.Create(testKeyRingName, body).CryptoKeyId(id).Do(); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
	}

	for _, tc := range []struct {
		name, mask, field string
		body              *cloudkms.CryptoKey
	}{
		{symName, "rotationPeriod", "rotationPeriod", &cloudkms.CryptoKey{RotationPeriod: "bogus"}},
		{symName, "nextRotationTime", "nextRotationTime", &cloudkms.CryptoKey{NextRotationTime: "bogus"}},
		{symName, "labels", "BAD", &cloudkms.CryptoKey{Labels: map[string]string{"BAD": "x"}}},
		{signName, "rotationPeriod", "rotationPeriod", &cloudkms.CryptoKey{RotationPeriod: "86400s"}},
	} {
		_, err := keys.Patch(tc.name, tc.body).UpdateMask(tc.mask).Do()
		wantStatus(t, err, "INVALID_ARGUMENT", tc.field)
	}

	got, err := keys.Get(symName).Do()
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.RotationPeriod != "86400s" || got.NextRotationTime != next || got.Labels["env"] != "dev" {
		t.Fatalf("a refused patch changed the key: %+v", got)
	}

	// Clearing both fields removes the rotation schedule.
	got, err = keys.Patch(symName, &cloudkms.CryptoKey{}).UpdateMask("rotationPeriod,nextRotationTime").Do()
	if err != nil {
		t.Fatalf("Patch removing the rotation schedule: %v", err)
	}

	if got.RotationPeriod != "" || got.NextRotationTime != "" {
		t.Fatalf("rotation schedule still set: %+v", got)
	}
}

// TestKMSRotationPeriodRequiresNextRotationTime covers create and patch: a
// rotationPeriod without a nextRotationTime is refused.
func TestKMSRotationPeriodRequiresNextRotationTime(t *testing.T) {
	svc, base := newKMSService(t)
	mustKeyRing(t, svc)

	keys := svc.Projects.Locations.KeyRings.CryptoKeys
	ckName := testKeyRingName + "/cryptoKeys/rot-key"
	next := base.Add(24 * time.Hour).Format(time.RFC3339)

	_, err := keys.Create(testKeyRingName, &cloudkms.CryptoKey{
		Purpose: "ENCRYPT_DECRYPT", RotationPeriod: "86400s",
	}).CryptoKeyId("rot-key").Do()
	wantStatus(t, err, "INVALID_ARGUMENT", "nextRotationTime")

	if _, err = keys.Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).CryptoKeyId("rot-key").Do(); err != nil {
		t.Fatalf("Create without a rotation schedule: %v", err)
	}

	_, err = keys.Patch(ckName, &cloudkms.CryptoKey{RotationPeriod: "86400s"}).UpdateMask("rotationPeriod").Do()
	wantStatus(t, err, "INVALID_ARGUMENT", "nextRotationTime")

	got, err := keys.Patch(ckName, &cloudkms.CryptoKey{RotationPeriod: "86400s", NextRotationTime: next}).
		UpdateMask("rotationPeriod,nextRotationTime").Do()
	if err != nil {
		t.Fatalf("Patch setting both fields: %v", err)
	}

	if got.RotationPeriod != "86400s" || got.NextRotationTime != next {
		t.Fatalf("rotation = %q next %q, want 86400s next %q", got.RotationPeriod, got.NextRotationTime, next)
	}

	_, err = keys.Patch(ckName, &cloudkms.CryptoKey{}).UpdateMask("nextRotationTime").Do()
	wantStatus(t, err, "INVALID_ARGUMENT", "nextRotationTime")
}

func TestKMSListVersionsNumericOrder(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	ck, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).CryptoKeyId("many").Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	const versions = 11

	api := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions
	for range versions - 1 {
		if _, err = api.Create(ck.Name, &cloudkms.CryptoKeyVersion{}).Do(); err != nil {
			t.Fatalf("Versions.Create: %v", err)
		}
	}

	list, err := api.List(ck.Name).Do()
	if err != nil {
		t.Fatalf("Versions.List: %v", err)
	}

	if len(list.CryptoKeyVersions) != versions {
		t.Fatalf("got %d versions, want %d", len(list.CryptoKeyVersions), versions)
	}

	for i, v := range list.CryptoKeyVersions {
		if want := ck.Name + "/cryptoKeyVersions/" + strconv.Itoa(versions-i); v.Name != want {
			t.Fatalf("version at index %d = %q, want %q", i, v.Name, want)
		}
	}
}

func TestKMSImportOnlyKeyRefusesGeneratedVersion(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	ck, err := svc.Projects.Locations.KeyRings.CryptoKeys.
		Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT", ImportOnly: true}).
		CryptoKeyId("imported").SkipInitialVersionCreation(true).Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	api := svc.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions

	_, err = api.Create(ck.Name, &cloudkms.CryptoKeyVersion{}).Do()
	wantStatus(t, err, "FAILED_PRECONDITION", "importOnly")

	list, err := api.List(ck.Name).Do()
	if err != nil {
		t.Fatalf("Versions.List: %v", err)
	}

	if len(list.CryptoKeyVersions) != 0 {
		t.Fatalf("a refused create left versions: %+v", list.CryptoKeyVersions)
	}
}

func TestKMSUpdatePrimaryVersionRequiresID(t *testing.T) {
	svc, _ := newKMSService(t)
	mustKeyRing(t, svc)

	keys := svc.Projects.Locations.KeyRings.CryptoKeys

	ck, err := keys.Create(testKeyRingName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).CryptoKeyId("k1").Do()
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, err = keys.UpdatePrimaryVersion(ck.Name, &cloudkms.UpdateCryptoKeyPrimaryVersionRequest{}).Do()
	wantStatus(t, err, "INVALID_ARGUMENT", "cryptoKeyVersionId")

	// A version that does not exist stays NOT_FOUND.
	_, err = keys.UpdatePrimaryVersion(ck.Name, &cloudkms.UpdateCryptoKeyPrimaryVersionRequest{CryptoKeyVersionId: "9"}).Do()
	assertAPICode(t, err, http.StatusNotFound)
}
