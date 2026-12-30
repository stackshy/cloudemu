package sts

import (
	"context"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

func newSTS(t *testing.T, opts ...config.Option) (*Mock, *config.FakeClock) {
	t.Helper()

	clock := config.NewFakeClock(time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC))

	return New(config.NewOptions(append(opts, config.WithClock(clock))...)), clock
}

func issue(t *testing.T, m *Mock, lifetime time.Duration, owner driver.SessionOwner) *driver.Session {
	t.Helper()

	s, err := m.IssueSession(t.Context(), lifetime, owner)
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}

	return s
}

func wantCode(t *testing.T, what string, err error, code cerrors.Code) {
	t.Helper()

	if err == nil || cerrors.GetCode(err) != code {
		t.Errorf("%s: err = %v, want %s", what, err, code)
	}
}

func testOwner() driver.SessionOwner {
	return driver.SessionOwner{
		ARN: "arn:aws:sts::123456789012:assumed-role/ops/s1", UserID: "AROA:s1", PolicyEntity: "ops", Kind: driver.SessionRole,
	}
}

// TestIssueSessionShape checks that a session has the shape real STS returns,
// and that two sessions share nothing a caller could guess from the other.
func TestIssueSessionShape(t *testing.T) {
	m, _ := newSTS(t, config.WithEnforceAuth())
	a, b := issue(t, m, time.Hour, testOwner()), issue(t, m, time.Hour, testOwner())

	for _, c := range []struct{ name, got, other, want string }{
		{"AccessKeyID", a.AccessKeyID, b.AccessKeyID, `^ASIA[A-Z2-7]{16}$`},
		{"SecretAccessKey", a.SecretAccessKey, b.SecretAccessKey, `^[A-Za-z0-9+/]{40}$`},
		{"SessionToken", a.SessionToken, b.SessionToken, `^[A-Za-z0-9+/]{300,}$`},
	} {
		if !regexp.MustCompile(c.want).MatchString(c.got) {
			t.Errorf("%s = %q, want shape %s", c.name, c.got, c.want)
		}

		if c.got == c.other {
			t.Errorf("two sessions have the same %s", c.name)
		}
	}
}

// TestSessionExpiry: a session is accepted with its own token until it
// expires, is refused as expired after that, and is forgotten a day later.
func TestSessionExpiry(t *testing.T) {
	ctx := t.Context()
	m, clock := newSTS(t, config.WithEnforceAuth())
	s := issue(t, m, 15*time.Minute, testOwner())

	if want := clock.Now().Add(15 * time.Minute); !s.Expiration.Equal(want) {
		t.Errorf("Expiration = %v, want %v", s.Expiration, want)
	}

	clock.Advance(15 * time.Minute)

	got, err := m.AuthenticateSession(ctx, s.AccessKeyID, s.SessionToken)
	if err != nil || *got != *s {
		t.Fatalf("AuthenticateSession before the expiry = %+v, %v, want %+v", got, err, s)
	}

	for name, c := range map[string][2]string{
		"unknown key": {"ASIAUNKNOWN000000000", s.SessionToken},
		"no token":    {s.AccessKeyID, ""},
		"wrong token": {s.AccessKeyID, s.SessionToken + "x"},
	} {
		_, err := m.AuthenticateSession(ctx, c[0], c[1])
		wantCode(t, name, err, cerrors.NotFound)
	}

	clock.Advance(time.Second)

	_, err = m.AuthenticateSession(ctx, s.AccessKeyID, s.SessionToken)
	wantCode(t, "expired session", err, cerrors.FailedPrecondition)

	clock.Advance(expiredRetention)
	issue(t, m, time.Hour, testOwner())

	_, err = m.AuthenticateSession(ctx, s.AccessKeyID, s.SessionToken)
	wantCode(t, "session that expired a day ago", err, cerrors.NotFound)

	if n := m.sessions.Len(); n != 1 {
		t.Errorf("%d sessions kept, want only the new one", n)
	}
}

func TestIssueSessionDefaultLifetime(t *testing.T) {
	m, clock := newSTS(t, config.WithEnforceAuth())

	if s := issue(t, m, 0, testOwner()); !s.Expiration.Equal(clock.Now().Add(defaultLifetime)) {
		t.Errorf("Expiration = %v, want %v after now", s.Expiration, defaultLifetime)
	}
}

// TestFixedSessionNeverAuthenticates: no session has fixed credentials, also
// without --enforce-auth. Each one names its own owner, however many are issued
// after it, and the token of one session never passes for another. That holds
// after a restore into an STS that enforces auth too.
func TestFixedSessionNeverAuthenticates(t *testing.T) {
	ctx := t.Context()
	open, _ := newSTS(t)
	first := driver.SessionOwner{ARN: "arn:aws:sts::123456789012:assumed-role/ra/sa", Kind: driver.SessionRole}
	a, b := issue(t, open, time.Hour, first), issue(t, open, time.Hour, testOwner())

	if a.AccessKeyID == b.AccessKeyID || a.SecretAccessKey == b.SecretAccessKey || a.SessionToken == b.SessionToken {
		t.Fatalf("two sessions share credentials: %+v and %+v", a, b)
	}

	enforced, _ := newSTS(t, config.WithEnforceAuth())
	copySTS(t, open, enforced)

	for name, m := range map[string]*Mock{"open": open, "enforced": enforced} {
		for _, s := range []*driver.Session{a, b} {
			if got, ok := m.SessionOwner(ctx, s.AccessKeyID); !ok || got != s.Owner {
				t.Errorf("%s: SessionOwner = %+v, %v, want %+v", name, got, ok, s.Owner)
			}

			if _, err := m.AuthenticateSession(ctx, s.AccessKeyID, s.SessionToken); err != nil {
				t.Errorf("%s: AuthenticateSession: %v", name, err)
			}
		}

		_, err := m.AuthenticateSession(ctx, a.AccessKeyID, b.SessionToken)
		wantCode(t, name, err, cerrors.NotFound)
	}
}

func copySTS(t *testing.T, from, to *Mock) {
	t.Helper()

	seg, err := snapshottest.Take(t.Context(), from, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if err := to.Restore(t.Context(), seg); err != nil {
		t.Fatalf("Restore: %v", err)
	}
}

// TestSessionSnapshot: a session authenticates after a restore until its own
// expiry, and a restore drops the sessions the snapshot does not hold.
func TestSessionSnapshot(t *testing.T) {
	ctx := t.Context()
	src, _ := newSTS(t, config.WithEnforceAuth())
	dst, clock := newSTS(t, config.WithEnforceAuth())
	kept, dropped := issue(t, src, time.Hour, testOwner()), issue(t, dst, time.Hour, testOwner())

	copySTS(t, src, dst)

	got, err := dst.AuthenticateSession(ctx, kept.AccessKeyID, kept.SessionToken)
	if err != nil || *got != *kept {
		t.Fatalf("restored session = %+v, %v, want %+v", got, err, kept)
	}

	if owner, ok := dst.SessionOwner(ctx, kept.AccessKeyID); !ok || owner != testOwner() {
		t.Errorf("restored owner = %+v, %v", owner, ok)
	}

	if _, ok := dst.SessionOwner(ctx, dropped.AccessKeyID); ok {
		t.Error("a session from before the restore is still known")
	}

	clock.Advance(time.Hour + time.Second)

	_, err = dst.AuthenticateSession(ctx, kept.AccessKeyID, kept.SessionToken)
	wantCode(t, "restored session past its expiry", err, cerrors.FailedPrecondition)

	if err := dst.Restore(ctx, snapshot.Segment{State: []byte("{")}); err == nil {
		t.Error("Restore accepted a broken segment")
	}
}

// TestSessionsConcurrent issues, checks and snapshots sessions at once.
func TestSessionsConcurrent(t *testing.T) {
	m, _ := newSTS(t, config.WithEnforceAuth())
	ctx := context.Background()

	var wg sync.WaitGroup

	for range 16 {
		wg.Go(func() {
			s, err := m.IssueSession(ctx, time.Hour, testOwner())
			if err != nil {
				t.Errorf("IssueSession: %v", err)

				return
			}

			if _, err := m.AuthenticateSession(ctx, s.AccessKeyID, s.SessionToken); err != nil {
				t.Errorf("AuthenticateSession: %v", err)
			}

			if _, ok := m.SessionOwner(ctx, s.AccessKeyID); !ok {
				t.Error("SessionOwner does not know the session")
			}

			if _, err := snapshottest.Take(ctx, m, snapshot.Options{}); err != nil {
				t.Errorf("Snapshot: %v", err)
			}
		})
	}

	wg.Wait()

	if n := m.sessions.Len(); n != 16 {
		t.Errorf("%d sessions, want 16", n)
	}
}

// TestSessionLifetimeBounds: STS takes 15 minutes to 12 hours for a role and
// up to 36 hours for a session a user mints for itself.
func TestSessionLifetimeBounds(t *testing.T) {
	m, _ := newSTS(t)

	for _, tc := range []struct {
		kind     driver.SessionKind
		lifetime time.Duration
		ok       bool
	}{
		{driver.SessionRole, 899 * time.Second, false},
		{driver.SessionRole, 15 * time.Minute, true},
		{driver.SessionRole, 12 * time.Hour, true},
		{driver.SessionRole, 12*time.Hour + time.Second, false},
		{driver.SessionUser, 36 * time.Hour, true},
		{driver.SessionFederation, 36*time.Hour + time.Second, false},
		{driver.SessionUser, -time.Second, false},
	} {
		_, err := m.IssueSession(t.Context(), tc.lifetime, driver.SessionOwner{Kind: tc.kind})
		if tc.ok != (err == nil) || err != nil && !cerrors.IsInvalidArgument(err) {
			t.Errorf("%s session for %v: %v, want accepted = %v", tc.kind, tc.lifetime, err, tc.ok)
		}
	}
}

func TestAssumedRole(t *testing.T) {
	m, _ := newSTS(t)

	for _, tt := range []struct{ arn, session, wantRole, wantSession string }{
		{"arn:aws:iam::123456789012:role/r", "s", "r", "s"},
		{"arn:aws:iam::123456789012:role/team/deploy/", "s", "deploy", "s"},
		{"plain", "", "plain", defaultSessionName},
		{"", "", defaultRole, defaultSessionName},
		{"arn:aws:iam::123456789012:role//", "s", defaultRole, "s"},
	} {
		if role, session := m.AssumedRole(t.Context(), tt.arn, tt.session); role != tt.wantRole || session != tt.wantSession {
			t.Errorf("%q, %q = %q, %q, want %q, %q", tt.arn, tt.session, role, session, tt.wantRole, tt.wantSession)
		}
	}
}

func TestSubjectDefaults(t *testing.T) {
	m, _ := newSTS(t)

	if got := m.FederatedUser(t.Context(), ""); got != defaultFederatedUser {
		t.Errorf("federated user = %q", got)
	}

	if got := m.FederatedUser(t.Context(), "bob"); got != "bob" {
		t.Errorf("federated user = %q, want bob", got)
	}

	if got := m.WebIdentityProvider(t.Context(), ""); got != defaultProvider {
		t.Errorf("provider = %q", got)
	}
}
