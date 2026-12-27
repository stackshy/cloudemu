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
}

// New returns an STS with no sessions.
func New(opts *config.Options) *Mock {
	return &Mock{opts: opts, sessions: memstore.New[driver.Session]()}
}
