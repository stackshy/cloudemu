package gcp

import "github.com/stackshy/cloudemu/v2/server"

// Handlers returns the handlers New builds for d, in dispatch order, so the
// routing golden can check that a row reaches every one.
//
//nolint:gocritic // Drivers is all interface fields, passed by value like New's.
func Handlers(d Drivers) []server.Handler {
	hs, _, _ := handlers(d)

	return hs
}
