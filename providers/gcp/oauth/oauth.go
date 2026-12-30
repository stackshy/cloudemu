// Package oauth holds the OAuth 2.0 access tokens Google issues to service
// accounts, from the token endpoint and from IAM Service Account Credentials.
package oauth

import (
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

var _ driver.AccessTokens = (*Mock)(nil)

// Mock holds the issued access tokens.
type Mock struct {
	opts *config.Options

	// issueMu makes the size check and the write of a new token one step.
	issueMu sync.Mutex
	// tokens is keyed by the token itself.
	tokens *memstore.Store[driver.AccessToken]

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns a Mock with no tokens.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{writes: writes, opts: opts, tokens: memstore.New[driver.AccessToken](counted)}
}
