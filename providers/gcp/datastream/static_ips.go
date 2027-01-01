package datastream

import "context"

// FetchStaticIPs lists the addresses Datastream connects from. They are a sample
// from the documentation ranges (RFC 5737), not Google's live list, which
// differs per location.
func (*Mock) FetchStaticIPs(context.Context, string, string) ([]string, error) {
	return []string{"192.0.2.10", "198.51.100.10", "203.0.113.10"}, nil
}
