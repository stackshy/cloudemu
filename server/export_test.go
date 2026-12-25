package server

import "slices"

// HandlersOf returns the handlers s was built with, in dispatch order, so the
// router tests can build a router from a cloud's server.
func HandlersOf(s *Server) []Handler {
	return slices.Clone(s.handlers)
}
