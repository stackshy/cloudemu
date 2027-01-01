package sts

import (
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestSessionPolicyIsKept: a session keeps its policies over a restore, and
// STS refuses a policy that is no document or is too long.
func TestSessionPolicyIsKept(t *testing.T) {
	ctx := t.Context()
	src, _ := newSTS(t, config.WithEnforceAuth())
	dst, _ := newSTS(t, config.WithEnforceAuth())

	owner := testOwner()
	owner.SessionPolicy = `{"Statement":[]}`
	owner.SessionPolicyARNs = "arn:aws:iam::aws:policy/ReadOnlyAccess"
	s := issue(t, src, time.Hour, owner)

	copySTS(t, src, dst)

	if got, ok := dst.SessionOwner(ctx, s.AccessKeyID); !ok || got != owner {
		t.Errorf("restored owner = %+v, want %+v", got, owner)
	}

	for name, bad := range map[string]struct {
		o      driver.SessionOwner
		reason string
	}{
		"no JSON":       {driver.SessionOwner{SessionPolicy: "{"}, "MalformedPolicyDocument"},
		"no statement":  {driver.SessionOwner{SessionPolicy: `{"Version":"2012-10-17"}`}, "MalformedPolicyDocument"},
		"too long":      {driver.SessionOwner{SessionPolicy: strings.Repeat("x", 2049)}, ""},
		"too many ARNs": {driver.SessionOwner{SessionPolicyARNs: strings.Repeat("arn:x ", 11)}, ""},
	} {
		_, err := src.IssueSession(ctx, time.Hour, bad.o)
		wantCode(t, name, err, cerrors.InvalidArgument)

		if got := cerrors.ReasonOf(err); got != bad.reason {
			t.Errorf("%s: reason %q, want %q", name, got, bad.reason)
		}
	}
}
