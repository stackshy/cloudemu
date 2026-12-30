package driver

import "context"

// OCILocalPeering is the gateways that peer two VCNs.
type OCILocalPeering interface {
	CreateLocalPeeringGateway(
		ctx context.Context, vcnID string, tags map[string]string,
	) (*OCILocalPeeringGateway, error)
	DeleteLocalPeeringGateway(ctx context.Context, id string) error
	DescribeLocalPeeringGateways(ctx context.Context, ids []string) ([]OCILocalPeeringGateway, error)
	ConnectLocalPeeringGateways(ctx context.Context, id, peerID string) error
}
