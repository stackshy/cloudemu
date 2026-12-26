// Package networking provides a portable networking API with cross-cutting concerns.
package networking

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/metrics"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// serviceLabel is the service label of the recorded, metered and injected calls.
const serviceLabel = "networking"

// Networking is the portable networking type wrapping a driver.
type Networking struct {
	driver   driver.Networking
	recorder *recorder.Recorder
	metrics  *metrics.Collector
	limiter  *ratelimit.Limiter
	injector *inject.Injector
	latency  time.Duration
}

func NewNetworking(d driver.Networking, opts ...Option) *Networking {
	n := &Networking{driver: d}
	for _, opt := range opts {
		opt(n)
	}

	return n
}

type Option func(*Networking)

func WithRecorder(r *recorder.Recorder) Option     { return func(n *Networking) { n.recorder = r } }
func WithMetrics(m *metrics.Collector) Option      { return func(n *Networking) { n.metrics = m } }
func WithRateLimiter(l *ratelimit.Limiter) Option  { return func(n *Networking) { n.limiter = l } }
func WithErrorInjection(i *inject.Injector) Option { return func(n *Networking) { n.injector = i } }
func WithLatency(d time.Duration) Option           { return func(n *Networking) { n.latency = d } }

func (n *Networking) do(_ context.Context, op string, input any, fn func() (any, error)) (any, error) {
	start := time.Now()

	if n.injector != nil {
		if err := n.injector.Check(&config.Call{Op: config.Op{Service: serviceLabel, Operation: op, CanFail: true}}); err != nil {
			n.record(op, input, nil, err, time.Since(start))
			return nil, err
		}
	}

	if n.limiter != nil {
		if err := n.limiter.Allow(); err != nil {
			n.record(op, input, nil, err, time.Since(start))
			return nil, err
		}
	}

	if n.latency > 0 {
		time.Sleep(n.latency)
	}

	out, err := fn()
	dur := time.Since(start)

	if n.metrics != nil {
		labels := map[string]string{"service": serviceLabel, "operation": op}
		n.metrics.Counter("calls_total", 1, labels)
		n.metrics.Histogram("call_duration", dur, labels)

		if err != nil {
			n.metrics.Counter("errors_total", 1, labels)
		}
	}

	n.record(op, input, out, err, dur)

	return out, err
}

func (n *Networking) record(op string, input, output any, err error, dur time.Duration) {
	if n.recorder != nil {
		n.recorder.Record(&recorder.Call{
			Service: serviceLabel, Operation: op, Input: input, Output: output, Error: err, Duration: dur,
		})
	}
}

func (n *Networking) CreateVPC(ctx context.Context, config driver.VPCConfig) (*driver.VPCInfo, error) {
	out, err := n.do(ctx, "CreateVPC", config, func() (any, error) { return n.driver.CreateVPC(ctx, config) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.VPCInfo), nil
}

func (n *Networking) DeleteVPC(ctx context.Context, id string) error {
	_, err := n.do(ctx, "DeleteVPC", id, func() (any, error) { return nil, n.driver.DeleteVPC(ctx, id) })
	return err
}

func (n *Networking) DescribeVPCs(ctx context.Context, ids []string) ([]driver.VPCInfo, error) {
	out, err := n.do(ctx, "DescribeVPCs", ids, func() (any, error) { return n.driver.DescribeVPCs(ctx, ids) })
	if err != nil {
		return nil, err
	}

	return out.([]driver.VPCInfo), nil
}

func (n *Networking) CreateSubnet(ctx context.Context, config driver.SubnetConfig) (*driver.SubnetInfo, error) {
	out, err := n.do(ctx, "CreateSubnet", config, func() (any, error) { return n.driver.CreateSubnet(ctx, config) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.SubnetInfo), nil
}

func (n *Networking) DeleteSubnet(ctx context.Context, id string) error {
	_, err := n.do(ctx, "DeleteSubnet", id, func() (any, error) { return nil, n.driver.DeleteSubnet(ctx, id) })
	return err
}

func (n *Networking) DescribeSubnets(ctx context.Context, ids []string) ([]driver.SubnetInfo, error) {
	out, err := n.do(ctx, "DescribeSubnets", ids, func() (any, error) { return n.driver.DescribeSubnets(ctx, ids) })
	if err != nil {
		return nil, err
	}

	return out.([]driver.SubnetInfo), nil
}

func (n *Networking) CreateSecurityGroup(ctx context.Context, config driver.SecurityGroupConfig) (*driver.SecurityGroupInfo, error) {
	out, err := n.do(ctx, "CreateSecurityGroup", config, func() (any, error) {
		return n.driver.CreateSecurityGroup(ctx, config)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.SecurityGroupInfo), nil
}

func (n *Networking) DeleteSecurityGroup(ctx context.Context, id string) error {
	_, err := n.do(ctx, "DeleteSecurityGroup", id, func() (any, error) {
		return nil, n.driver.DeleteSecurityGroup(ctx, id)
	})

	return err
}

func (n *Networking) DescribeSecurityGroups(ctx context.Context, ids []string) ([]driver.SecurityGroupInfo, error) {
	out, err := n.do(ctx, "DescribeSecurityGroups", ids, func() (any, error) {
		return n.driver.DescribeSecurityGroups(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.SecurityGroupInfo), nil
}

//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (n *Networking) AddIngressRule(ctx context.Context, groupID string, rule driver.SecurityRule) error {
	_, err := n.do(ctx, "AddIngressRule", rule, func() (any, error) {
		return nil, n.driver.AddIngressRule(ctx, groupID, rule)
	})

	return err
}

//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (n *Networking) AddEgressRule(ctx context.Context, groupID string, rule driver.SecurityRule) error {
	_, err := n.do(ctx, "AddEgressRule", rule, func() (any, error) {
		return nil, n.driver.AddEgressRule(ctx, groupID, rule)
	})

	return err
}

//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (n *Networking) RemoveIngressRule(ctx context.Context, groupID string, rule driver.SecurityRule) error {
	_, err := n.do(ctx, "RemoveIngressRule", rule, func() (any, error) {
		return nil, n.driver.RemoveIngressRule(ctx, groupID, rule)
	})

	return err
}

//nolint:gocritic // hugeParam: rule is passed by value to satisfy the Networking driver interface.
func (n *Networking) RemoveEgressRule(ctx context.Context, groupID string, rule driver.SecurityRule) error {
	_, err := n.do(ctx, "RemoveEgressRule", rule, func() (any, error) {
		return nil, n.driver.RemoveEgressRule(ctx, groupID, rule)
	})

	return err
}

// CreatePeeringConnection creates a VPC peering connection.
func (n *Networking) CreatePeeringConnection(
	ctx context.Context, config driver.PeeringConfig,
) (*driver.PeeringConnection, error) {
	out, err := n.do(ctx, "CreatePeeringConnection", config, func() (any, error) {
		return n.driver.CreatePeeringConnection(ctx, config)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.PeeringConnection), nil
}

// AcceptPeeringConnection accepts a pending peering connection.
func (n *Networking) AcceptPeeringConnection(ctx context.Context, peeringID string) error {
	_, err := n.do(ctx, "AcceptPeeringConnection", peeringID, func() (any, error) {
		return nil, n.driver.AcceptPeeringConnection(ctx, peeringID)
	})

	return err
}

// RejectPeeringConnection rejects a pending peering connection.
func (n *Networking) RejectPeeringConnection(ctx context.Context, peeringID string) error {
	_, err := n.do(ctx, "RejectPeeringConnection", peeringID, func() (any, error) {
		return nil, n.driver.RejectPeeringConnection(ctx, peeringID)
	})

	return err
}

// DeletePeeringConnection deletes a peering connection.
func (n *Networking) DeletePeeringConnection(ctx context.Context, peeringID string) error {
	_, err := n.do(ctx, "DeletePeeringConnection", peeringID, func() (any, error) {
		return nil, n.driver.DeletePeeringConnection(ctx, peeringID)
	})

	return err
}

// DescribePeeringConnections returns peering connections matching the given IDs.
func (n *Networking) DescribePeeringConnections(
	ctx context.Context, ids []string,
) ([]driver.PeeringConnection, error) {
	out, err := n.do(ctx, "DescribePeeringConnections", ids, func() (any, error) {
		return n.driver.DescribePeeringConnections(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.PeeringConnection), nil
}

// CreateNATGateway creates a NAT gateway.
func (n *Networking) CreateNATGateway(
	ctx context.Context, config driver.NATGatewayConfig,
) (*driver.NATGateway, error) {
	out, err := n.do(ctx, "CreateNATGateway", config, func() (any, error) {
		return n.driver.CreateNATGateway(ctx, config)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.NATGateway), nil
}

// DeleteNATGateway deletes a NAT gateway.
func (n *Networking) DeleteNATGateway(ctx context.Context, id string) error {
	_, err := n.do(ctx, "DeleteNATGateway", id, func() (any, error) {
		return nil, n.driver.DeleteNATGateway(ctx, id)
	})

	return err
}

// DescribeNATGateways returns NAT gateways matching the given IDs.
func (n *Networking) DescribeNATGateways(
	ctx context.Context, ids []string,
) ([]driver.NATGateway, error) {
	out, err := n.do(ctx, "DescribeNATGateways", ids, func() (any, error) {
		return n.driver.DescribeNATGateways(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.NATGateway), nil
}

// CreateFlowLog creates a flow log.
func (n *Networking) CreateFlowLog(
	ctx context.Context, config driver.FlowLogConfig,
) (*driver.FlowLog, error) {
	out, err := n.do(ctx, "CreateFlowLog", config, func() (any, error) {
		return n.driver.CreateFlowLog(ctx, config)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.FlowLog), nil
}

// DeleteFlowLog deletes a flow log.
func (n *Networking) DeleteFlowLog(ctx context.Context, id string) error {
	_, err := n.do(ctx, "DeleteFlowLog", id, func() (any, error) {
		return nil, n.driver.DeleteFlowLog(ctx, id)
	})

	return err
}

// DescribeFlowLogs returns flow logs matching the given IDs.
func (n *Networking) DescribeFlowLogs(
	ctx context.Context, ids []string,
) ([]driver.FlowLog, error) {
	out, err := n.do(ctx, "DescribeFlowLogs", ids, func() (any, error) {
		return n.driver.DescribeFlowLogs(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.FlowLog), nil
}

// GetFlowLogRecords returns flow log records for the specified flow log.
func (n *Networking) GetFlowLogRecords(
	ctx context.Context, flowLogID string, limit int,
) ([]driver.FlowLogRecord, error) {
	out, err := n.do(ctx, "GetFlowLogRecords", flowLogID, func() (any, error) {
		return n.driver.GetFlowLogRecords(ctx, flowLogID, limit)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.FlowLogRecord), nil
}

// CreateRouteTable creates a route table.
func (n *Networking) CreateRouteTable(
	ctx context.Context, config driver.RouteTableConfig,
) (*driver.RouteTable, error) {
	out, err := n.do(ctx, "CreateRouteTable", config, func() (any, error) {
		return n.driver.CreateRouteTable(ctx, config)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.RouteTable), nil
}

// DeleteRouteTable deletes a route table.
func (n *Networking) DeleteRouteTable(ctx context.Context, id string) error {
	_, err := n.do(ctx, "DeleteRouteTable", id, func() (any, error) {
		return nil, n.driver.DeleteRouteTable(ctx, id)
	})

	return err
}

// DescribeRouteTables returns route tables matching the given IDs.
func (n *Networking) DescribeRouteTables(
	ctx context.Context, ids []string,
) ([]driver.RouteTable, error) {
	out, err := n.do(ctx, "DescribeRouteTables", ids, func() (any, error) {
		return n.driver.DescribeRouteTables(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.RouteTable), nil
}

// CreateRoute adds a route to a route table.
func (n *Networking) CreateRoute(
	ctx context.Context, routeTableID, destinationCIDR, targetID, targetType string,
) error {
	_, err := n.do(ctx, "CreateRoute", routeTableID, func() (any, error) {
		return nil, n.driver.CreateRoute(ctx, routeTableID, destinationCIDR, targetID, targetType)
	})

	return err
}

// DeleteRoute removes a route from a route table.
func (n *Networking) DeleteRoute(ctx context.Context, routeTableID, destinationCIDR string) error {
	_, err := n.do(ctx, "DeleteRoute", routeTableID, func() (any, error) {
		return nil, n.driver.DeleteRoute(ctx, routeTableID, destinationCIDR)
	})

	return err
}

// CreateNetworkACL creates a network ACL.
func (n *Networking) CreateNetworkACL(
	ctx context.Context, vpcID string, tags map[string]string,
) (*driver.NetworkACL, error) {
	out, err := n.do(ctx, "CreateNetworkACL", vpcID, func() (any, error) {
		return n.driver.CreateNetworkACL(ctx, vpcID, tags)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.NetworkACL), nil
}

// DeleteNetworkACL deletes a network ACL.
func (n *Networking) DeleteNetworkACL(ctx context.Context, id string) error {
	_, err := n.do(ctx, "DeleteNetworkACL", id, func() (any, error) {
		return nil, n.driver.DeleteNetworkACL(ctx, id)
	})

	return err
}

// DescribeNetworkACLs returns network ACLs matching the given IDs.
func (n *Networking) DescribeNetworkACLs(
	ctx context.Context, ids []string,
) ([]driver.NetworkACL, error) {
	out, err := n.do(ctx, "DescribeNetworkACLs", ids, func() (any, error) {
		return n.driver.DescribeNetworkACLs(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.NetworkACL), nil
}

// AddNetworkACLRule adds a rule to a network ACL.
func (n *Networking) AddNetworkACLRule(
	ctx context.Context, aclID string, rule *driver.NetworkACLRule,
) error {
	_, err := n.do(ctx, "AddNetworkACLRule", aclID, func() (any, error) {
		return nil, n.driver.AddNetworkACLRule(ctx, aclID, rule)
	})

	return err
}

// RemoveNetworkACLRule removes a rule from a network ACL.
func (n *Networking) RemoveNetworkACLRule(
	ctx context.Context, aclID string, ruleNumber int, egress bool,
) error {
	_, err := n.do(ctx, "RemoveNetworkACLRule", aclID, func() (any, error) {
		return nil, n.driver.RemoveNetworkACLRule(ctx, aclID, ruleNumber, egress)
	})

	return err
}

// CreateInternetGateway creates an internet gateway.
func (n *Networking) CreateInternetGateway(
	ctx context.Context, cfg driver.InternetGatewayConfig,
) (*driver.InternetGateway, error) {
	out, err := n.do(ctx, "CreateInternetGateway", cfg, func() (any, error) {
		return n.driver.CreateInternetGateway(ctx, cfg)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.InternetGateway), nil
}

// DeleteInternetGateway deletes an internet gateway.
func (n *Networking) DeleteInternetGateway(
	ctx context.Context, id string,
) error {
	_, err := n.do(ctx, "DeleteInternetGateway", id, func() (any, error) {
		return nil, n.driver.DeleteInternetGateway(ctx, id)
	})

	return err
}

// DescribeInternetGateways returns internet gateways
// matching the given IDs.
func (n *Networking) DescribeInternetGateways(
	ctx context.Context, ids []string,
) ([]driver.InternetGateway, error) {
	out, err := n.do(ctx, "DescribeInternetGateways", ids, func() (any, error) {
		return n.driver.DescribeInternetGateways(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.InternetGateway), nil
}

// AttachInternetGateway attaches an internet gateway to a VPC.
func (n *Networking) AttachInternetGateway(
	ctx context.Context, igwID, vpcID string,
) error {
	_, err := n.do(ctx, "AttachInternetGateway", igwID, func() (any, error) {
		return nil, n.driver.AttachInternetGateway(ctx, igwID, vpcID)
	})

	return err
}

// DetachInternetGateway detaches an internet gateway from a VPC.
func (n *Networking) DetachInternetGateway(
	ctx context.Context, igwID, vpcID string,
) error {
	_, err := n.do(ctx, "DetachInternetGateway", igwID, func() (any, error) {
		return nil, n.driver.DetachInternetGateway(ctx, igwID, vpcID)
	})

	return err
}

// AllocateAddress allocates a new elastic IP address.
//
//nolint:gocritic // hugeParam: cfg is passed by value to satisfy the Networking driver interface.
func (n *Networking) AllocateAddress(
	ctx context.Context, cfg driver.ElasticIPConfig,
) (*driver.ElasticIP, error) {
	out, err := n.do(ctx, "AllocateAddress", cfg, func() (any, error) {
		return n.driver.AllocateAddress(ctx, cfg)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.ElasticIP), nil
}

// ReleaseAddress releases an elastic IP address.
func (n *Networking) ReleaseAddress(
	ctx context.Context, allocationID string,
) error {
	_, err := n.do(ctx, "ReleaseAddress", allocationID, func() (any, error) {
		return nil, n.driver.ReleaseAddress(ctx, allocationID)
	})

	return err
}

// DescribeAddresses returns elastic IPs matching the given IDs.
func (n *Networking) DescribeAddresses(
	ctx context.Context, ids []string,
) ([]driver.ElasticIP, error) {
	out, err := n.do(ctx, "DescribeAddresses", ids, func() (any, error) {
		return n.driver.DescribeAddresses(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.ElasticIP), nil
}

// AssociateAddress associates an elastic IP with an instance.
func (n *Networking) AssociateAddress(
	ctx context.Context, allocationID, instanceID string,
) (string, error) {
	out, err := n.do(ctx, "AssociateAddress", allocationID, func() (any, error) {
		return n.driver.AssociateAddress(ctx, allocationID, driver.AssociateAddressInput{InstanceID: instanceID})
	})
	if err != nil {
		return "", err
	}

	return out.(string), nil
}

// DisassociateAddress removes an elastic IP association.
func (n *Networking) DisassociateAddress(
	ctx context.Context, associationID string,
) error {
	_, err := n.do(ctx, "DisassociateAddress", associationID, func() (any, error) {
		return nil, n.driver.DisassociateAddress(ctx, associationID)
	})

	return err
}

// AssociateRouteTable associates a route table with a subnet.
func (n *Networking) AssociateRouteTable(
	ctx context.Context, routeTableID, subnetID string,
) (*driver.RouteTableAssociation, error) {
	out, err := n.do(ctx, "AssociateRouteTable", routeTableID, func() (any, error) {
		return n.driver.AssociateRouteTable(ctx, routeTableID, subnetID)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.RouteTableAssociation), nil
}

// DisassociateRouteTable removes a route table association.
func (n *Networking) DisassociateRouteTable(
	ctx context.Context, associationID string,
) error {
	_, err := n.do(ctx, "DisassociateRouteTable", associationID, func() (any, error) {
		return nil, n.driver.DisassociateRouteTable(ctx, associationID)
	})

	return err
}

// CreateVPCEndpoint creates a VPC endpoint.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (n *Networking) CreateVPCEndpoint(
	ctx context.Context, config driver.VPCEndpointConfig,
) (*driver.VPCEndpoint, error) {
	out, err := n.do(ctx, "CreateVPCEndpoint", config, func() (any, error) {
		return n.driver.CreateVPCEndpoint(ctx, config)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.VPCEndpoint), nil
}

// DeleteVPCEndpoint deletes a VPC endpoint.
func (n *Networking) DeleteVPCEndpoint(
	ctx context.Context, id string,
) error {
	_, err := n.do(ctx, "DeleteVPCEndpoint", id, func() (any, error) {
		return nil, n.driver.DeleteVPCEndpoint(ctx, id)
	})

	return err
}

// DescribeVPCEndpoints returns VPC endpoints matching
// the given IDs.
func (n *Networking) DescribeVPCEndpoints(
	ctx context.Context, ids []string,
) ([]driver.VPCEndpoint, error) {
	out, err := n.do(ctx, "DescribeVPCEndpoints", ids, func() (any, error) {
		return n.driver.DescribeVPCEndpoints(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.VPCEndpoint), nil
}

// ModifyVPCEndpoint modifies a VPC endpoint.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (n *Networking) ModifyVPCEndpoint(
	ctx context.Context, id string, config driver.VPCEndpointConfig,
) (*driver.VPCEndpoint, error) {
	out, err := n.do(ctx, "ModifyVPCEndpoint", id, func() (any, error) {
		return n.driver.ModifyVPCEndpoint(ctx, id, config)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.VPCEndpoint), nil
}

func (n *Networking) UpdateVPCTags(ctx context.Context, id string, tags map[string]string) error {
	_, err := n.do(ctx, "UpdateVPCTags", id, func() (any, error) {
		return nil, n.driver.UpdateVPCTags(ctx, id, tags)
	})

	return err
}

func (n *Networking) RemoveVPCTags(ctx context.Context, id string, keys []string) error {
	_, err := n.do(ctx, "RemoveVPCTags", id, func() (any, error) {
		return nil, n.driver.RemoveVPCTags(ctx, id, keys)
	})

	return err
}

func (n *Networking) UpdateSubnetTags(ctx context.Context, id string, tags map[string]string) error {
	_, err := n.do(ctx, "UpdateSubnetTags", id, func() (any, error) {
		return nil, n.driver.UpdateSubnetTags(ctx, id, tags)
	})

	return err
}

func (n *Networking) RemoveSubnetTags(ctx context.Context, id string, keys []string) error {
	_, err := n.do(ctx, "RemoveSubnetTags", id, func() (any, error) {
		return nil, n.driver.RemoveSubnetTags(ctx, id, keys)
	})

	return err
}

func (n *Networking) UpdateSecurityGroupTags(ctx context.Context, id string, tags map[string]string) error {
	_, err := n.do(ctx, "UpdateSecurityGroupTags", id, func() (any, error) {
		return nil, n.driver.UpdateSecurityGroupTags(ctx, id, tags)
	})

	return err
}

func (n *Networking) RemoveSecurityGroupTags(ctx context.Context, id string, keys []string) error {
	_, err := n.do(ctx, "RemoveSecurityGroupTags", id, func() (any, error) {
		return nil, n.driver.RemoveSecurityGroupTags(ctx, id, keys)
	})

	return err
}

// The wrapper forwards the optional networking capabilities so a caller
// holding a *Networking sees the same capability set as the driver beneath it.
// Without this the wrapper would hide them and every optional capability would
// look unimplemented.

// ModifyVPCAttribute sets the DNS attributes of a VPC.
func (n *Networking) ModifyVPCAttribute(
	ctx context.Context, id string, update driver.VPCAttributeUpdate,
) error {
	attrs, ok := n.driver.(driver.VPCAttributes)
	if !ok {
		return errUnsupportedCapability("VPC attributes")
	}

	_, err := n.do(ctx, "ModifyVPCAttribute", id, func() (any, error) {
		return nil, attrs.ModifyVPCAttribute(ctx, id, update)
	})

	return err
}

// DescribeNetworkInterfaces returns interfaces matching the given IDs.
func (n *Networking) DescribeNetworkInterfaces(
	ctx context.Context, ids []string,
) ([]driver.NetworkInterface, error) {
	enis, ok := n.driver.(driver.NetworkInterfaces)
	if !ok {
		return nil, errUnsupportedCapability("network interfaces")
	}

	out, err := n.do(ctx, "DescribeNetworkInterfaces", ids, func() (any, error) {
		return enis.DescribeNetworkInterfaces(ctx, ids)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.NetworkInterface), nil
}

// DetachNetworkInterface detaches an interface from its attachment.
func (n *Networking) DetachNetworkInterface(
	ctx context.Context, attachmentID string, force bool,
) error {
	enis, ok := n.driver.(driver.NetworkInterfaces)
	if !ok {
		return errUnsupportedCapability("network interfaces")
	}

	_, err := n.do(ctx, "DetachNetworkInterface", attachmentID, func() (any, error) {
		return nil, enis.DetachNetworkInterface(ctx, attachmentID, force)
	})

	return err
}

// DeleteNetworkInterface deletes an interface.
func (n *Networking) DeleteNetworkInterface(ctx context.Context, id string) error {
	enis, ok := n.driver.(driver.NetworkInterfaces)
	if !ok {
		return errUnsupportedCapability("network interfaces")
	}

	_, err := n.do(ctx, "DeleteNetworkInterface", id, func() (any, error) {
		return nil, enis.DeleteNetworkInterface(ctx, id)
	})

	return err
}

func errUnsupportedCapability(what string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "this driver does not model %s", what)
}
