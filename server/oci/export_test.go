package oci

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
)

// Handlers returns the handlers New builds for d, in dispatch order, so the
// routing golden can check that a row reaches every one.
//
//nolint:gocritic // Drivers is all interface fields, passed by value like New's.
func Handlers(d Drivers) []server.Handler {
	if d.WorkRequests == nil {
		d.WorkRequests = workrequest.New(config.NewOptions(d.identityOptions()...))
	}

	return handlers(d)
}
