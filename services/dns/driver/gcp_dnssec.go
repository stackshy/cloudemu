package driver

import "cmp"

// The defaults of a Cloud DNS dnssecConfig.
const (
	GCPDNSSECOff           = "off"
	GCPDNSSECNonExistence3 = "nsec3"
)

// FillGCPDefaults sets the fields left out to the defaults of Cloud DNS, so
// managedZones.update replaces the stored config instead of merging into it.
func (c *DNSSECConfig) FillGCPDefaults() {
	c.State = cmp.Or(c.State, GCPDNSSECOff)
	c.NonExistence = cmp.Or(c.NonExistence, GCPDNSSECNonExistence3)

	if c.DefaultKeySpecs == nil {
		c.DefaultKeySpecs = []DNSKeySpec{}
	}
}
