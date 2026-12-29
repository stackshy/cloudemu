package databricks

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
)

func tokenObjects() workspaceObjects {
	return workspaceObjects{
		lines: 1,
		add: func(ctx context.Context, m *Mock, ws string, n int) error {
			_, _, err := m.CreateToken(ctx, ws, fmt.Sprintf("t%d", n), time.Hour)

			return err
		},
		read: func(ctx context.Context, m *Mock, ws string) ([]string, error) {
			tokens, err := m.ListTokens(ctx, ws)

			return each(tokens), err
		},
	}
}

func TestTokensPerWorkspace(t *testing.T) { checkWorkspaceObjects(t, tokenObjects()) }

func TestTokensConcurrent(t *testing.T) { checkConcurrentObjects(t, tokenObjects()) }

func TestTokenLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	now := m.opts.Clock.Now().UnixMilli()

	const tokens = 11 // the ids get a second digit

	for n := range tokens {
		value, info, err := m.CreateToken(ctx, "", "", time.Duration(n)*time.Second)
		requireNoError(t, err)
		assertEqual(t, "dapi"+info.ID, value)
		assertEqual(t, now, info.CreatedAt)

		want := now + int64(n)*1000
		if n == 0 {
			want = 0 // does not expire
		}

		assertEqual(t, want, info.ExpiresAt)
	}

	list, err := m.ListTokens(ctx, "")
	requireNoError(t, err)
	assertEqual(t, tokens, len(list))
	assertEqual(t, "11", list[tokens-1].ID)

	requireNoError(t, m.DeleteToken(ctx, "", "11"))
	assertEqual(t, errors.NotFound, errors.GetCode(m.DeleteToken(ctx, "", "11")))
	assertEqual(t, errors.InvalidArgument, errors.GetCode(m.DeleteToken(ctx, "", "")))
	assertEqual(t, errors.NotFound, errors.GetCode(m.DeleteToken(ctx, "1", "1")))
}
