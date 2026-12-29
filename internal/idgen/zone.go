package idgen

// AWSZoneID maps an availability-zone name to its zone id (us-east-1a ->
// us-east-1-az1), matching DescribeAvailabilityZones. Returns "" for an unset
// or unrecognized zone rather than inventing an id.
func AWSZoneID(zone string) string {
	if zone == "" {
		return ""
	}

	last := zone[len(zone)-1]
	if last < 'a' || last > 'z' {
		return ""
	}

	return zone[:len(zone)-1] + "-az" + string(rune('1'+(last-'a')))
}
