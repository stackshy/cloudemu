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

	// sessions holds the credentials the auth gate can verify, by access key id.
	sessions *memstore.Store[driver.Session]
	// identities holds who a temporary access key id stands for when requests
	// are not authenticated, by access key id.
	identities *memstore.Store[driver.SessionOwner]
}

// New returns an STS with no sessions.
func New(opts *config.Options) *Mock {
	return &Mock{
		opts:       opts,
		sessions:   memstore.New[driver.Session](),
		identities: memstore.New[driver.SessionOwner](),
	}
}
