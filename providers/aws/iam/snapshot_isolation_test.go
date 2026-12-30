package iam

import (
	"errors"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestFrozenViewIsolatedFromWrites: writes after a snapshot is frozen do not
// change what it encodes to, and need not wait for the encoding.
func TestFrozenViewIsolatedFromWrites(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	doc := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`

	if _, err := m.CreateUser(ctx, driver.UserConfig{Name: "u", Tags: map[string]string{"env": "before"}}); err != nil {
		t.Fatal(err)
	}

	if _, err := m.CreateGroup(ctx, driver.GroupConfig{Name: "g"}); err != nil {
		t.Fatal(err)
	}

	policy, err := m.CreatePolicy(ctx, driver.PolicyConfig{Name: "p", PolicyDocument: doc})
	if err != nil {
		t.Fatal(err)
	}

	if err := m.PutUserPolicy(ctx, "u", "inline", doc); err != nil {
		t.Fatal(err)
	}

	err = snapshottest.Isolated(ctx, m, func() error {
		return errors.Join(
			m.AttachUserPolicy(ctx, "u", policy.ARN),
			m.PutUserPolicy(ctx, "u", "second", doc),
			m.PutGroupPolicy(ctx, "g", "inline", doc),
			m.AddUserToGroup(ctx, "u", "g"),
			m.TagUser(ctx, "u", map[string]string{"env": "after"}),
		)
	})
	if err != nil {
		t.Fatal(err)
	}
}
