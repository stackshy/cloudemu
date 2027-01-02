package iam

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const lifeEmail = "robot-sa@p.iam.gserviceaccount.com"

func newLifecycleMock() (*Mock, *config.FakeClock) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	return New(config.NewOptions(config.WithClock(clock), config.WithProjectID("p"))), clock
}

func createLifeAccount(t *testing.T, m *Mock) *driver.UserInfo {
	t.Helper()

	u, err := m.CreateUser(context.Background(), driver.UserConfig{Name: lifeEmail, Path: "p"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	return u
}

func TestUndeleteUserRestoresKeysAndDisabled(t *testing.T) {
	ctx := context.Background()
	m, _ := newLifecycleMock()
	u := createLifeAccount(t, m)

	if len(u.ID) != uniqueIDDigits {
		t.Fatalf("uniqueId = %q, want %d digits", u.ID, uniqueIDDigits)
	}

	key, err := m.CreateAccessKey(ctx, driver.AccessKeyConfig{UserName: lifeEmail})
	if err != nil {
		t.Fatalf("key: %v", err)
	}

	if err = m.SetAccessKeyDisabled(ctx, lifeEmail, key.AccessKeyID, true); err != nil {
		t.Fatalf("disable key: %v", err)
	}

	if err = m.SetUserDisabled(ctx, lifeEmail, true); err != nil {
		t.Fatalf("disable: %v", err)
	}

	if err = m.DeleteUser(ctx, lifeEmail); err != nil {
		t.Fatalf("delete: %v", err)
	}

	restored, err := m.UndeleteUser(ctx, u.ID)
	if err != nil {
		t.Fatalf("undelete: %v", err)
	}

	if restored.ID != u.ID || !m.UserDisabled(lifeEmail) || !m.AccessKeyDisabled(key.AccessKeyID) {
		t.Fatalf("restored %+v lost its id, disabled bit or key state", restored)
	}
}

func TestRecreatedUserStartsFresh(t *testing.T) {
	ctx := context.Background()
	m, clock := newLifecycleMock()
	first := createLifeAccount(t, m)

	if _, err := m.CreateAccessKey(ctx, driver.AccessKeyConfig{UserName: lifeEmail}); err != nil {
		t.Fatalf("key: %v", err)
	}

	if err := m.DeleteUser(ctx, lifeEmail); err != nil {
		t.Fatalf("delete: %v", err)
	}

	second := createLifeAccount(t, m)
	keys, err := m.ListAccessKeys(ctx, lifeEmail)

	if err != nil || len(keys) != 0 || second.ID == first.ID {
		t.Fatalf("recreated account: id %s (was %s), keys %v, err %v", second.ID, first.ID, keys, err)
	}

	if _, err = m.UndeleteUser(ctx, first.ID); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("undelete over a live account: %v, want AlreadyExists", err)
	}

	clock.Advance(accountUndeleteWindow)

	if _, err = m.UndeleteUser(ctx, first.ID); !cerrors.IsNotFound(err) {
		t.Fatalf("undelete after 30 days: %v, want NotFound", err)
	}
}

func TestUserKeyQuota(t *testing.T) {
	ctx := context.Background()
	m, _ := newLifecycleMock()
	createLifeAccount(t, m)

	for i := range maxUserKeys {
		if err := m.ImportAccessKey(ctx, lifeEmail, fmt.Sprintf("k%d", i), "secret"); err != nil {
			t.Fatalf("key %d: %v", i, err)
		}
	}

	if err := m.ImportAccessKey(ctx, lifeEmail, "extra", "secret"); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("11th key: %v, want FailedPrecondition", err)
	}

	if _, err := m.CreateAccessKey(ctx, driver.AccessKeyConfig{UserName: lifeEmail}); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("11th created key: %v, want FailedPrecondition", err)
	}

	if err := m.ImportAccessKey(ctx, lifeEmail, "system", systemKeyMarker); err != nil {
		t.Fatalf("a Google-managed key does not count: %v", err)
	}
}

func TestRoleDeleteUndeleteWindows(t *testing.T) {
	ctx := context.Background()
	m, clock := newLifecycleMock()
	cfg := driver.RoleConfig{Name: "myRole", Path: "p", AssumeRolePolicyDoc: "{}"}

	if _, err := m.CreateRole(ctx, cfg); err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := m.UndeleteRole(ctx, "myRole"); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("undelete a live role: %v", err)
	}

	if err := m.DeleteRole(ctx, "myRole"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := m.CreateRole(ctx, cfg); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("reuse of a deleted id: %v, want FailedPrecondition", err)
	}

	clock.Advance(roleUndeleteWindow)

	if _, err := m.UndeleteRole(ctx, "myRole"); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("undelete after 7 days: %v, want FailedPrecondition", err)
	}

	if got := m.DeletedRoles(ctx); len(got) != 1 {
		t.Fatalf("deleted roles = %+v, want the one still reserved", got)
	}

	clock.Advance(roleIDReservation)

	if _, err := m.CreateRole(ctx, cfg); err != nil {
		t.Fatalf("id free after the reservation: %v", err)
	}
}

func TestSnapshotKeepsTombstonesAndDisabled(t *testing.T) {
	ctx := context.Background()
	m, _ := newLifecycleMock()
	u := createLifeAccount(t, m)

	if err := m.DeleteUser(ctx, lifeEmail); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := m.CreateRole(ctx, driver.RoleConfig{Name: "goneRole", Path: "p"}); err != nil {
		t.Fatalf("role: %v", err)
	}

	if err := m.DeleteRole(ctx, "goneRole"); err != nil {
		t.Fatalf("delete role: %v", err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	next, _ := newLifecycleMock()
	if err = next.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if _, err = next.UndeleteRole(ctx, "goneRole"); err != nil {
		t.Fatalf("undelete role after restore: %v", err)
	}

	if recreated := createLifeAccount(t, next); recreated.ID == u.ID {
		t.Fatal("generation counter lost across restore")
	}
}

// The unique id of a service account finds it after a restore, and undeletes
// it once it is deleted.
func TestUniqueIDAfterRestore(t *testing.T) {
	ctx := context.Background()
	src, _ := newLifecycleMock()
	id := createLifeAccount(t, src).ID

	seg, err := snapshottest.Take(ctx, src, snapshot.Options{})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	m, _ := newLifecycleMock()
	if err := m.Restore(ctx, seg); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if email, ok := m.UserByUniqueID(id); !ok || email != lifeEmail {
		t.Fatalf("lookup by unique id: %q, %v", email, ok)
	}

	if err := m.DeleteUser(ctx, lifeEmail); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if u, err := m.UndeleteUser(ctx, id); err != nil || u.ID != id {
		t.Fatalf("undelete by unique id: %+v, %v", u, err)
	}
}

// The resource name of a service account names one of its own project.
func TestGetUserByResourceName(t *testing.T) {
	ctx := context.Background()
	m, _ := newLifecycleMock()
	createLifeAccount(t, m)

	for _, project := range []string{"p", "-"} {
		if _, err := m.GetUser(ctx, "projects/"+project+"/serviceAccounts/"+lifeEmail); err != nil {
			t.Errorf("project %s: %v", project, err)
		}
	}

	_, err := m.GetUser(ctx, "projects/other/serviceAccounts/"+lifeEmail)
	if cerrors.ReasonOf(err) != driver.ReasonForeignAccount || !cerrors.IsNotFound(err) {
		t.Errorf("foreign project: %v", err)
	}
}

// An uploaded certificate is stored without the caller's PEM headers, so it can
// neither pose as a Google-managed key nor escape the key quota. It records the
// key type and algorithm like a key made here, and survives a restore.
func TestUploadAccessKey(t *testing.T) {
	ctx := context.Background()
	m, clock := newLifecycleMock()
	createLifeAccount(t, m)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	from := clock.Now().UTC()
	until := from.AddDate(1, 0, 0)
	tmpl := x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: from, NotAfter: until}

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	kept := string(pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE",
		Headers: map[string]string{
			driver.GCPKeyTypeHeader:      driver.GCPKeyUserManaged,
			driver.GCPKeyAlgorithmHeader: driver.GCPKeyAlgRSA2048,
		},
		Bytes: der,
	}))
	marked := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Headers: map[string]string{"Key-Type": "SYSTEM_MANAGED"}, Bytes: der})

	for range maxUserKeys {
		k, uploadErr := m.UploadAccessKey(ctx, lifeEmail, marked)
		if uploadErr != nil || k.SecretAccessKey != kept || k.UserName != lifeEmail ||
			k.KeyType != driver.GCPKeyUserManaged || k.KeyOrigin != "USER_PROVIDED" || k.KeyAlgorithm != driver.GCPKeyAlgRSA2048 ||
			k.ValidAfterTime != from.Format(time.RFC3339) || k.ValidBeforeTime != until.Format(time.RFC3339) {
			t.Fatalf("upload = %+v, %v", k, uploadErr)
		}
	}

	if _, err = m.UploadAccessKey(ctx, lifeEmail, marked); !cerrors.IsFailedPrecondition(err) {
		t.Fatalf("11th key: %v, want FailedPrecondition", err)
	}

	if _, err = m.UploadAccessKey(ctx, "ghost", marked); !cerrors.IsNotFound(err) {
		t.Fatalf("unknown account: %v, want NotFound", err)
	}

	if _, err = m.UploadAccessKey(ctx, lifeEmail, []byte("nope")); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("no certificate: %v, want InvalidArgument", err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	next, nextClock := newLifecycleMock()
	if err = next.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	keys, err := next.ListAccessKeys(ctx, lifeEmail)
	if err != nil || len(keys) != maxUserKeys || keys[0].SecretAccessKey != kept || keys[0].Status != keyStatusActive {
		t.Fatalf("keys after restore = %+v, %v", keys, err)
	}

	// After the certificate expires, ListAccessKeys reports the key Inactive
	// and SigningKeys omits it.
	nextClock.Advance(2 * 366 * 24 * time.Hour)

	expired, err := next.ListAccessKeys(ctx, lifeEmail)
	if err != nil || len(expired) != maxUserKeys || expired[0].Status != keyStatusInactive {
		t.Fatalf("expired keys = %+v, %v, want all Inactive", expired, err)
	}

	if signing, ok := next.SigningKeys(ctx, lifeEmail); !ok || len(signing.Keys) != 0 {
		t.Fatalf("SigningKeys after expiry = %+v, %v, want none", signing, ok)
	}
}

// TestCustomRoleQuota pins GCP-058: a project and an organization hold 300
// custom roles each, and a deleted role counts until its undelete window ends.
func TestCustomRoleQuota(t *testing.T) {
	m, clock := newLifecycleMock()

	for _, project := range []string{"p", "other", "organizations:1"} {
		ctx := scope.WithProject(context.Background(), project)

		for i := range maxCustomRoles {
			if _, err := m.CreateRole(ctx, driver.RoleConfig{Name: fmt.Sprintf("r%d", i)}); err != nil {
				t.Fatalf("%s role %d: %v", project, i, err)
			}
		}

		if _, err := m.CreateRole(ctx, driver.RoleConfig{Name: "extra"}); cerrors.GetCode(err) != cerrors.ResourceExhausted {
			t.Fatalf("%s role 301: %v, want ResourceExhausted", project, err)
		}
	}

	ctx := context.Background()

	if _, err := m.CreateRole(ctx, driver.RoleConfig{Name: "r0"}); !cerrors.IsAlreadyExists(err) {
		t.Fatalf("existing id at the limit: %v, want AlreadyExists", err)
	}

	if err := m.DeleteRole(ctx, "r0"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := m.CreateRole(ctx, driver.RoleConfig{Name: "extra"}); cerrors.GetCode(err) != cerrors.ResourceExhausted {
		t.Fatalf("a freshly deleted role freed its slot: %v", err)
	}

	clock.Advance(roleUndeleteWindow)

	if _, err := m.CreateRole(ctx, driver.RoleConfig{Name: "extra"}); err != nil {
		t.Fatalf("create after the undelete window: %v", err)
	}
}

// Concurrent creates cannot pass the custom role limit together.
func TestCustomRoleQuotaConcurrent(t *testing.T) {
	ctx := context.Background()
	m, _ := newLifecycleMock()

	var (
		wg      sync.WaitGroup
		created atomic.Int64
	)

	for i := range maxCustomRoles + 50 {
		wg.Go(func() {
			if _, err := m.CreateRole(ctx, driver.RoleConfig{Name: fmt.Sprintf("r%d", i)}); err == nil {
				created.Add(1)
			}
		})
	}

	wg.Wait()

	if created.Load() != maxCustomRoles {
		t.Fatalf("created %d roles, want %d", created.Load(), maxCustomRoles)
	}
}
