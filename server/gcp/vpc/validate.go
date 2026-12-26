package vpc

import (
	"net"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

// writeInvalidField answers 400 invalid in the wording compute uses for a
// rejected field value.
func writeInvalidField(w http.ResponseWriter, field, value, detail string) {
	msg := "Invalid value for field '" + field + "': '" + value + "'."
	if detail != "" {
		msg += " " + detail
	}

	gcprest.WriteError(w, http.StatusBadRequest, "invalid", msg)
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
