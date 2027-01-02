package iam

import (
	"fmt"
	"strings"
	"testing"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func wantRefusal(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func newSigner(t *testing.T) *Mock {
	t.Helper()

	m, _ := newLifecycleMock()
	if _, err := m.CreateUser(t.Context(), driver.UserConfig{Name: lifeEmail, Path: "p"}); err != nil {
		t.Fatal(err)
	}

	return m
}

func TestKeyRulesGCP(t *testing.T) {
	m := newSigner(t)
	ctx := t.Context()

	if alg, err := m.NewKeyAlgorithmGCP(ctx, "", ""); err != nil || alg != driver.GCPKeyAlgRSA2048 {
		t.Errorf("default algorithm = %q, %v", alg, err)
	}

	if _, err := m.NewKeyAlgorithmGCP(ctx, "", driver.GCPKeyAlgRSA1024); cerrors.GetCode(err) != cerrors.Unimplemented {
		t.Errorf("1024-bit key = %v, want Unimplemented", err)
	}

	_, err := m.NewKeyAlgorithmGCP(ctx, "BAD", "")
	wantRefusal(t, err, "privateKeyType: BAD")

	_, err = m.NewKeyAlgorithmGCP(ctx, "", "BAD")
	wantRefusal(t, err, "keyAlgorithm: BAD")

	wantRefusal(t, m.CheckKeyTypesGCP(ctx, []string{driver.GCPKeyUserManaged, driver.GCPKeyUserManaged}), "keyTypes: USER_MANAGED")

	if _, err := m.EnsureSystemManagedKey(ctx, lifeEmail, "sys", systemKeyMarker+"\nmaterial"); err != nil {
		t.Fatal(err)
	}

	if k, err := m.FindAccessKeyGCP(ctx, lifeEmail, "sys"); err != nil || k.AccessKeyID != "sys" {
		t.Errorf("key = %v, %v", k, err)
	}

	_, err = m.FindAccessKeyGCP(ctx, lifeEmail, "none")
	wantRefusal(t, err, "service account key none not found")
	wantRefusal(t, m.CheckKeyChangeGCP(ctx, lifeEmail, "sys"), "Google-managed service account keys")

	if err := m.SetAccessKeyDisabled(ctx, lifeEmail, "sys", true); err != nil {
		t.Fatal(err)
	}

	wantRefusal(t, m.CheckKeyEnabledGCP(ctx, "sys"), "The signing key is disabled.")
}

func TestSignAndTokenRulesGCP(t *testing.T) {
	m := newSigner(t)
	ctx := t.Context()
	now := m.opts.Clock.Now()

	for payload, want := range map[string]string{
		"[]":                                    "JWT Claims Set",
		`{"exp":"x"}`:                           "integer timestamp",
		fmt.Sprintf(`{"exp":%d}`, now.Unix()-1): "must not be in the past",
		fmt.Sprintf(`{"exp":%d}`, now.Add(13*time.Hour).Unix()): "no more than 12 hours",
	} {
		wantRefusal(t, m.CheckJWTClaimsGCP(ctx, payload), want)
	}

	for _, payload := range []string{`{}`, fmt.Sprintf(`{"exp":%d}`, now.Add(time.Hour).Unix())} {
		if err := m.CheckJWTClaimsGCP(ctx, payload); err != nil {
			t.Errorf("payload %s: %v", payload, err)
		}
	}

	scopes := []string{"https://www.googleapis.com/auth/cloud-platform"}
	if d, err := m.TokenLifetimeGCP(ctx, lifeEmail, "", scopes); err != nil || d != time.Hour {
		t.Errorf("default lifetime = %v, %v", d, err)
	}

	_, err := m.TokenLifetimeGCP(ctx, lifeEmail, "3601s", scopes)
	wantRefusal(t, err, "Invalid lifetime")

	_, err = m.TokenLifetimeGCP(ctx, lifeEmail, "", nil)
	wantRefusal(t, err, "invalid argument")

	_, err = m.TokenLifetimeGCP(ctx, lifeEmail, "", []string{"not-a-scope"})
	wantRefusal(t, err, "Invalid OAuth scope")

	if _, err = m.TokenLifetimeGCP(ctx, "none", "", scopes); !cerrors.IsPermissionDenied(err) {
		t.Errorf("missing account = %v, want PermissionDenied", err)
	}

	if err := m.SetUserDisabled(ctx, lifeEmail, true); err != nil {
		t.Fatal(err)
	}

	_, err = m.TokenLifetimeGCP(ctx, lifeEmail, "", scopes)
	wantRefusal(t, err, "is disabled.")
}
