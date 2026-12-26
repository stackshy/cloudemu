package vpc

import (
	"net"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	maxResourceNameLen = 63
	maxRoutePriority   = 65535
	nameRegexText      = "(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?)"
)

// validResourceName reports whether name matches the RFC1035 label pattern
// every compute resource name must satisfy: 1-63 characters, a lowercase
// letter first, then lowercase letters, digits and dashes, not ending in a dash.
func validResourceName(name string) bool {
	if name == "" || len(name) > maxResourceNameLen || name[len(name)-1] == '-' {
		return false
	}

	for i := 0; i < len(name); i++ {
		if !labelChar(name[i], i == 0) {
			return false
		}
	}

	return true
}

// labelChar reports whether c may appear at its position of a label: a
// lowercase letter anywhere, a digit or dash after the first character.
func labelChar(c byte, first bool) bool {
	if c >= 'a' && c <= 'z' {
		return true
	}

	return !first && (c == '-' || (c >= '0' && c <= '9'))
}

// writeInvalidField answers 400 invalid in the wording compute uses for a
// rejected field value.
func writeInvalidField(w http.ResponseWriter, field, value, detail string) {
	msg := "Invalid value for field '" + field + "': '" + value + "'."
	if detail != "" {
		msg += " " + detail
	}

	gcprest.WriteError(w, http.StatusBadRequest, "invalid", msg)
}

// checkResourceName writes the real name-validation error and returns false
// when name is not a valid compute resource name. An empty name keeps the
// existing "name required" answer.
func checkResourceName(w http.ResponseWriter, name string) bool {
	if name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "name required")
		return false
	}

	if !validResourceName(name) {
		writeInvalidField(w, "resource.name", name, "Must be a match of regex '"+nameRegexText+"'")
		return false
	}

	return true
}

// parseCIDR parses an IPv4 or IPv6 range and requires the address to be the
// network address of its prefix, as compute does for every range field.
func parseCIDR(s string) (*net.IPNet, bool) {
	ip, n, err := net.ParseCIDR(s)
	if err != nil || !ip.Equal(n.IP) {
		return nil, false
	}

	return n, true
}

// cidrsOverlap reports whether two ranges share any address.
func cidrsOverlap(a, b *net.IPNet) bool {
	return a.Contains(b.IP) || b.Contains(a.IP)
}
