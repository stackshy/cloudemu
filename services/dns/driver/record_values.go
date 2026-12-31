package driver

import (
	"net/netip"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Address record types.
const (
	recordTypeA    = "A"
	recordTypeAAAA = "AAAA"
)

// ReasonInvalidAddress is an InvalidArgument for an A or AAAA value that is not
// an address of the right family.
const ReasonInvalidAddress = "InvalidAddress"

// InvalidRecordValue is the detail of a ReasonInvalidAddress error. Wire
// handlers use it to build each cloud's own error.
type InvalidRecordValue struct {
	RecordType string // "A" or "AAAA"
	Index      int    // position of the bad value
	Value      string
}

// InvalidAddress returns the ReasonInvalidAddress error of a bad value.
func InvalidAddress(v InvalidRecordValue) error {
	field, family := "ipv4Address", "IPv4"
	if v.RecordType == recordTypeAAAA {
		field, family = "ipv6Address", "IPv6"
	}

	if v.Value == "" {
		return cerrors.NewReasonf(cerrors.InvalidArgument, ReasonInvalidAddress,
			"The resource record is missing field '%s'.", field).WithDetails(v)
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, ReasonInvalidAddress,
		"The value '%s' of field '%s' is not a valid %s address.", v.Value, field, family).WithDetails(v)
}

// ValidateAddresses checks the values of an A or AAAA record. An A value must
// be dotted IPv4 text and an AAAA value must be IPv6 text with no zone. The
// clouds go by the text form, so an IPv4-mapped address like ::ffff:1.2.3.4
// is a valid AAAA value and not a valid A value. It returns the
// InvalidAddress error of the first bad value, or nil. Other record types
// always pass.
func ValidateAddresses(recordType string, values []string) error {
	rtype := strings.ToUpper(recordType)
	if rtype != recordTypeA && rtype != recordTypeAAAA {
		return nil
	}

	for i, v := range values {
		if !validAddress(rtype, v) {
			return InvalidAddress(InvalidRecordValue{RecordType: rtype, Index: i, Value: v})
		}
	}

	return nil
}

// validAddress reports whether v is an address of the family rtype wants.
func validAddress(rtype, v string) bool {
	ip, err := netip.ParseAddr(v)
	if err != nil {
		return false
	}

	if rtype == recordTypeA {
		return ip.Is4() && !strings.Contains(v, ":")
	}

	return strings.Contains(v, ":") && ip.Zone() == ""
}
