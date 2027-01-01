package driver

import "context"

// OCIDHCP is the DHCP options of a VCN.
type OCIDHCP interface {
	CreateDHCPOptions(
		ctx context.Context, vcnID, name, serverType string, customDNS, searchDomains []string,
	) (*OCIDHCPOptions, error)
	DeleteDHCPOptions(ctx context.Context, id string) error
	DescribeDHCPOptions(ctx context.Context, ids []string) ([]OCIDHCPOptions, error)
	UpdateDHCPOptions(
		ctx context.Context, id string, name *string, serverType string, customDNS, searchDomains []string,
	) (*OCIDHCPOptions, error)
}
