package ssm_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	ssmdriver "github.com/stackshy/cloudemu/v2/services/parameterstore/driver"
)

type reentrantStore struct{ lifecycletest.Reentrant }

func (s *reentrantStore) PutObject(ctx context.Context, _, _ string, _ []byte, _ string, _ map[string]string) error {
	s.Called(ctx)

	return nil
}

func TestUnlockEffects(t *testing.T) {
	m := newMock()
	store := &reentrantStore{}
	store.Back = func(ctx context.Context) { _, _ = m.ListCommands(ctx, ssmdriver.CommandQuery{}) }
	m.SetOutputStore(store)

	lifecycletest.Deferred(t, &store.Reentrant, func(ctx context.Context) error {
		_, err := m.SendCommand(ctx, ssmdriver.CommandConfig{
			InstanceIDs: []string{"i-0123456789abcdef0"}, DocumentName: "AWS-RunShellScript", OutputS3BucketName: "out",
			Parameters: map[string][]string{"commands": {"uptime"}},
		})

		return err
	})

	if store.Calls() != 1 {
		t.Fatalf("objects written = %d, want 1", store.Calls())
	}
}
