package driver

import "strings"

// ARMStart describes an ARM operation of service that clients poll at path.
// The record's name is the path in lower case, as ARM paths ignore case, and
// its parent the subscription of the path.
//
// The caller sets ResultPath when ARM also sends a Location header: to path
// itself when both headers carry one URL, to the start's Name when Location is
// the only header.
func ARMStart(path, service, typ, target string) Start {
	s := Start{Name: strings.ToLower(path), Service: service, Type: typ, Target: target}

	if rest, ok := strings.CutPrefix(s.Name, "/subscriptions/"); ok {
		s.Parent, _, _ = strings.Cut(rest, "/")
	}

	return s
}
