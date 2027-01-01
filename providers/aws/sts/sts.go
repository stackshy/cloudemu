// Package sts holds the temporary security credentials AWS STS issues. STS
// credentials work in every region, so one Mock is shared by all of them.
package sts

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

var _ driver.Sessions = (*Mock)(nil)

// Mock is the account's STS state.
type Mock struct {
	opts *config.Options

	// sessions holds the issued credentials, by access key id.
	sessions *memstore.Store[driver.Session]

	writes *memstore.Counter // of the whole state, for Generation
}

// New returns an STS with no sessions.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()

	return &Mock{writes: writes, opts: opts, sessions: memstore.New[driver.Session](memstore.WithCounter(writes))}
}
