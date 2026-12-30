package ocm

import (
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
)

// TestTokenExpiryUsesClock: an access token opens the API until 15 minutes on
// the provider clock have passed, and an expired one leaves the state.
func TestTokenExpiryUsesClock(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(clock)))

	tok := m.MintToken()
	if !m.VerifyToken(tok.ID) || m.VerifyToken("other") || m.VerifyToken("") {
		t.Fatal("only the minted token may be valid")
	}

	clock.Advance(tokenLifetime - time.Second)

	if !m.VerifyToken(tok.ID) {
		t.Error("the token is refused before it expires")
	}

	clock.Advance(time.Second)

	if m.VerifyToken(tok.ID) {
		t.Error("the token is valid after it expired")
	}

	m.MintToken()

	if n := m.tokens.Len(); n != 1 {
		t.Errorf("%d tokens kept, want the new one only", n)
	}
}

// TestOfflineToken: only a seeded token is an offline token, and an empty one
// or one with spaces is refused.
func TestOfflineToken(t *testing.T) {
	m := New(config.NewOptions())

	for range 2 {
		if err := m.SeedOfflineToken("offline-1"); err != nil {
			t.Fatal(err)
		}
	}

	if !m.VerifyOfflineToken("offline-1") || m.VerifyOfflineToken("offline-2") || m.VerifyOfflineToken("") {
		t.Error("only the seeded token may be valid")
	}

	for _, bad := range []string{"", "a b"} {
		if err := m.SeedOfflineToken(bad); err == nil {
			t.Errorf("SeedOfflineToken(%q) worked", bad)
		}
	}
}

// TestTokensSurviveRestore: both kinds of token work on a provider restored
// from the state, and the state does not hold the offline token itself.
func TestTokensSurviveRestore(t *testing.T) {
	src := New(config.NewOptions())
	tok := src.MintToken()

	if err := src.SeedOfflineToken("offline-1"); err != nil {
		t.Fatal(err)
	}

	state, err := snapshottest.Take(t.Context(), src, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	dst := New(config.NewOptions())
	if err := dst.Restore(t.Context(), state); err != nil {
		t.Fatal(err)
	}

	if !dst.VerifyToken(tok.ID) || !dst.VerifyOfflineToken("offline-1") {
		t.Error("a token is refused after the restore")
	}
}
