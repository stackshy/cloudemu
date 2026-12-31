package iam

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func TestAccessKeyByID(t *testing.T) {
	m := newTestMock()
	ctx := context.Background()

	if _, err := m.CreateUser(ctx, driver.UserConfig{Name: "dave"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	ak, err := m.CreateAccessKey(ctx, driver.AccessKeyConfig{UserName: "dave"})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	got, ok := m.AccessKeyByID(ctx, ak.AccessKeyID)
	if !ok {
		t.Fatal("AccessKeyByID: want ok=true for a registered key")
	}

	if got.SecretAccessKey != ak.SecretAccessKey {
		t.Fatalf("secret mismatch: %q != %q", got.SecretAccessKey, ak.SecretAccessKey)
	}
	if got.UserName != "dave" {
		t.Fatalf("UserName: want dave, got %q", got.UserName)
	}
	if got.AccountID != "123456789012" {
		t.Fatalf("AccountID: want 123456789012, got %q", got.AccountID)
	}
	if got.UserARN == "" {
		t.Fatal("UserARN: want the owning user's ARN, got empty")
	}
}

func TestAccessKeyByIDUnknown(t *testing.T) {
	m := newTestMock()
	if _, ok := m.AccessKeyByID(context.Background(), "AKIADOESNOTEXIST0000"); ok {
		t.Fatal("AccessKeyByID: want ok=false for an unknown key")
	}
}

// TestAccessKeyByIDInactive: a key that was set to Inactive cannot sign, also
// after a restore, and works again once it is Active.
func TestAccessKeyByIDInactive(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	_, err := m.CreateUser(ctx, driver.UserConfig{Name: "dave"})
	requireNoError(t, err)

	ak, err := m.CreateAccessKey(ctx, driver.AccessKeyConfig{UserName: "dave"})
	requireNoError(t, err)
	requireNoError(t, m.UpdateAccessKey(ctx, "dave", ak.AccessKeyID, "Inactive"))

	if _, ok := m.AccessKeyByID(ctx, ak.AccessKeyID); ok {
		t.Error("an Inactive key still resolves")
	}

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))

	if _, ok := restored.AccessKeyByID(ctx, ak.AccessKeyID); ok {
		t.Error("an Inactive key resolves after a restore")
	}

	requireNoError(t, m.UpdateAccessKey(ctx, "dave", ak.AccessKeyID, "Active"))

	if _, ok := m.AccessKeyByID(ctx, ak.AccessKeyID); !ok {
		t.Error("a key set back to Active does not resolve")
	}
}
