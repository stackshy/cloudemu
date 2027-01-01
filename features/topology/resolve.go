package topology

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Resolve walks through DNS zones and returns matching record values for the
// hostname. Without a DNS service it returns an Unimplemented error.
func (e *Engine) Resolve(ctx context.Context, hostname string) ([]string, error) {
	if e.dns == nil {
		return nil, cerrors.New(cerrors.Unimplemented, "DNS is not emulated for this provider")
	}

	zones, err := e.dns.ListZones(ctx, scope.Scope{})
	if err != nil {
		return nil, err
	}

	for _, zone := range zones {
		suffix := zone.DNSName
		if suffix == "" {
			suffix = zone.Name
		}

		if !isSubdomain(hostname, suffix) {
			continue
		}

		records, err := e.dns.ListRecords(ctx, zone.ID)
		if err != nil {
			continue
		}

		for _, rec := range records {
			// Route 53 stores record names as FQDNs (trailing dot) while a query
			// hostname may omit it, so compare trailing-dot-insensitively.
			if strings.TrimSuffix(rec.Name, ".") == strings.TrimSuffix(hostname, ".") &&
				isResolvableType(rec.Type) {
				if rec.RoutingPolicy != nil {
					return rec.RoutingPolicy.Rrdatas(), nil
				}

				return rec.Values, nil
			}
		}
	}

	return nil, nil
}

// isSubdomain checks if hostname is equal to or a subdomain of the zone name.
func isSubdomain(hostname, zoneName string) bool {
	hostname = strings.TrimSuffix(hostname, ".")
	zoneName = strings.TrimSuffix(zoneName, ".")

	if hostname == zoneName {
		return true
	}

	return strings.HasSuffix(hostname, "."+zoneName)
}

// isResolvableType returns true for record types that resolve to addresses.
func isResolvableType(recordType string) bool {
	switch recordType {
	case "A", "AAAA", "CNAME":
		return true
	default:
		return false
	}
}
