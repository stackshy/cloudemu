package databricks

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.Tokens = (*Mock)(nil)

// tokenPrefix starts the value of every personal access token.
const tokenPrefix = "dapi"

// CreateToken creates a personal access token.
func (m *Mock) CreateToken(
	_ context.Context, workspaceID, comment string, lifetime time.Duration,
) (string, *driver.TokenInfo, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return "", nil, err
	}
	defer done()

	now := m.opts.Clock.Now()
	info := driver.TokenInfo{ID: strconv.FormatInt(m.tokenSeq.Add(1), 10), Comment: comment, CreatedAt: now.UnixMilli()}

	if lifetime > 0 {
		info.ExpiresAt = now.Add(lifetime).UnixMilli()
	}

	m.tokens.Set(ws.key(info.ID), info)

	return tokenPrefix + info.ID, &info, nil
}

// ListTokens lists the tokens, oldest first.
func (m *Mock) ListTokens(_ context.Context, workspaceID string) ([]driver.TokenInfo, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	out := []driver.TokenInfo{}

	rangeWorkspace(m.tokens, ws, func(_ string, t driver.TokenInfo) { out = append(out, t) })
	// Ids are a counter: the longer one is the newer one.
	slices.SortFunc(out, func(a, b driver.TokenInfo) int {
		return cmp.Or(cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
	})

	return out, nil
}

// DeleteToken revokes a token.
func (m *Mock) DeleteToken(_ context.Context, workspaceID, tokenID string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if tokenID == "" {
		return errors.New(errors.InvalidArgument, "token_id is required")
	}

	if !m.tokens.Delete(ws.key(tokenID)) {
		return errors.Newf(errors.NotFound, "token %s does not exist", tokenID)
	}

	return nil
}
