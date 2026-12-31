package oauth

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const testEmail = "app@proj.iam.gserviceaccount.com"

func newOAuth(t *testing.T) (*Mock, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC))

	return New(config.NewOptions(config.WithClock(clock))), clock
}

func issue(t *testing.T, m *Mock, email string, lifetime time.Duration) *driver.AccessToken {
	t.Helper()

	tok, err := m.IssueAccessToken(t.Context(), email, lifetime)
	if err != nil {
		t.Fatalf("IssueAccessToken: %v", err)
	}

	return tok
}

func wantGone(t *testing.T, what string, m *Mock, token string) {
	t.Helper()

	if got, err := m.AccessToken(t.Context(), token); cerrors.GetCode(err) != cerrors.NotFound {
		t.Errorf("%s: AccessToken = %+v, %v, want NotFound", what, got, err)
	}
}

func wantLive(t *testing.T, what string, m *Mock, want *driver.AccessToken) {
	t.Helper()

	if got, err := m.AccessToken(t.Context(), want.Token); err != nil || *got != *want {
		t.Errorf("%s: AccessToken = %+v, %v, want %+v", what, got, err, want)
	}
}

// TestAccessTokenExpiry: a token works until the moment it expires, and the
// next issue forgets it.
func TestAccessTokenExpiry(t *testing.T) {
	m, clock := newOAuth(t)
	tok := issue(t, m, testEmail, time.Minute)

	if !strings.HasPrefix(tok.Token, tokenPrefix) || !tok.Expires.Equal(clock.Now().Add(time.Minute)) {
		t.Fatalf("issued %+v", tok)
	}

	wantGone(t, "unknown token", m, "ya29.c.nope")

	clock.Advance(time.Minute - time.Second)
	wantLive(t, "a second before the expiry", m, tok)

	clock.Advance(time.Second)
	wantGone(t, "at the expiry", m, tok.Token)

	issue(t, m, testEmail, time.Hour)

	if n := m.tokens.Len(); n != 1 {
		t.Errorf("%d tokens held, want only the new one", n)
	}
}

// TestAccessTokenBound: a full store drops the token that expires next.
func TestAccessTokenBound(t *testing.T) {
	m, _ := newOAuth(t)
	expires := func(d time.Duration) time.Time { return m.opts.Clock.Now().Add(d) }

	for _, tok := range []driver.AccessToken{
		{Token: "soon", Email: testEmail, Expires: expires(time.Minute)},
		{Token: "late", Email: testEmail, Expires: expires(time.Hour)},
	} {
		m.tokens.Set(tok.Token, tok)
	}

	for i := m.tokens.Len(); i < maxTokens; i++ {
		tok := driver.AccessToken{Token: "fill" + time.Duration(i).String(), Email: testEmail, Expires: expires(time.Hour)}
		m.tokens.Set(tok.Token, tok)
	}

	tok := issue(t, m, testEmail, time.Hour)

	if n := m.tokens.Len(); n != maxTokens {
		t.Errorf("%d tokens held, want %d", n, maxTokens)
	}

	wantGone(t, "the token that expires next", m, "soon")
	wantLive(t, "the new token", m, tok)
}

func TestRevokeAccessTokens(t *testing.T) {
	m, _ := newOAuth(t)
	a, b, c := issue(t, m, testEmail, time.Hour), issue(t, m, testEmail, time.Hour), issue(t, m, testEmail, time.Hour)
	other := issue(t, m, "other@x", time.Hour)

	m.RevokeAccessToken(t.Context(), a.Token)
	wantGone(t, "the revoked token", m, a.Token)
	wantLive(t, "another token of the account", m, b)

	m.RevokeAccountTokens(t.Context(), testEmail)
	wantGone(t, "a token of the account", m, b.Token)
	wantGone(t, "a token of the account", m, c.Token)
	wantLive(t, "another account's token", m, other)
}

// TestAccessTokenSnapshot: a restored token keeps its expiry, a token issued
// after the snapshot is gone, and a segment without tokens clears them.
func TestAccessTokenSnapshot(t *testing.T) {
	m, clock := newOAuth(t)
	tok := issue(t, m, testEmail, time.Hour)

	seg, err := snapshottest.Take(t.Context(), m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	later := issue(t, m, testEmail, time.Hour)

	clock.Advance(30 * time.Minute)

	if err := m.Restore(t.Context(), seg); err != nil {
		t.Fatal(err)
	}

	wantLive(t, "after the restore", m, tok)
	wantGone(t, "issued after the snapshot", m, later.Token)

	clock.Advance(30 * time.Minute)
	wantGone(t, "restored, at the expiry", m, tok.Token)

	if err := m.Restore(t.Context(), snapshot.Segment{State: []byte(`{"tokens":[]}`)}); err == nil {
		t.Error("restore of a damaged segment: want an error")
	}

	if err := m.Restore(t.Context(), snapshot.Segment{}); err != nil || m.tokens.Len() != 0 {
		t.Errorf("restore of an empty segment: %v, %d tokens held", err, m.tokens.Len())
	}
}

func TestAccessTokensConcurrent(t *testing.T) {
	m, clock := newOAuth(t)

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			for i := range 100 {
				tok, err := m.IssueAccessToken(t.Context(), testEmail, time.Duration(i%5+1)*time.Second)
				if err != nil {
					t.Error(err)
					return
				}

				_, _ = m.AccessToken(t.Context(), tok.Token)

				if i%10 == 0 {
					m.RevokeAccountTokens(t.Context(), testEmail)
				}

				if _, err := snapshottest.Take(t.Context(), m, snapshot.Options{}); err != nil {
					t.Error(err)
				}

				clock.Advance(100 * time.Millisecond)
			}
		})
	}

	wg.Wait()
}
