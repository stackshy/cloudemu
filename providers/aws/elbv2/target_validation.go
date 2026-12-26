package elbv2

import (
	"context"
	"net/netip"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	serverlessdriver "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// InstanceResolver is the slice of the EC2 mock RegisterTargets needs to check
// instance targets. Unwired, instance ids are not checked.
type InstanceResolver interface {
	DescribeInstances(
		ctx context.Context, instanceIDs []string, filters []computedriver.DescribeFilter,
		opts ...computedriver.DescribeInstancesOptions,
	) ([]computedriver.Instance, error)
}

// FunctionResolver is the slice of the Lambda mock RegisterTargets needs to
// check lambda targets. Unwired, function ARNs are not checked.
type FunctionResolver interface {
	GetFunction(ctx context.Context, name string) (*serverlessdriver.FunctionInfo, error)
}

// SetInstanceResolver wires the EC2 mock in.
func (m *Mock) SetInstanceResolver(r InstanceResolver) { m.instanceResolver = r }

// SetFunctionResolver wires the Lambda mock in.
func (m *Mock) SetFunctionResolver(r FunctionResolver) { m.functionResolver = r }

const (
	targetTypeInstance = "instance"
	targetTypeIP       = "ip"
	targetTypeALB      = "alb"
	azAll              = "all"
	instanceRunning    = "running"
)

// invalidTarget builds an InvalidTarget error.
func invalidTarget(format string, args ...any) error {
	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ELBReasonInvalidTarget, format, args...)
}

// validateTargets checks every target against the target group's type before
// anything is registered, so a bad target rejects the whole batch. The AWS API
// reference lists InvalidTarget for a target that does not exist, is not in the
// target group's VPC, or is of an unsupported kind, and says an instance must be
// in the running state. The VPC membership check is not done: target groups
// accept any VpcId string here. The API reference publishes no message text; the
// wording used here is the community-reported one.
func (m *Mock) validateTargets(ctx context.Context, tg *driver.TargetGroupInfo, targets []driver.Target) error {
	switch tg.TargetType {
	case targetTypeLambda:
		return m.validateLambdaTargets(ctx, targets)
	case targetTypeIP:
		return validateIPTargets(targets)
	case targetTypeALB:
		return m.validateALBTargets(targets)
	default:
		return m.validateInstanceTargets(ctx, targets)
	}
}

func (m *Mock) validateInstanceTargets(ctx context.Context, targets []driver.Target) error {
	if m.instanceResolver == nil {
		return nil
	}

	var notFound, notRunning []string

	for _, t := range targets {
		insts, err := m.instanceResolver.DescribeInstances(ctx, []string{t.ID}, nil)
		if err != nil || len(insts) == 0 {
			notFound = append(notFound, t.ID)
			continue
		}

		if insts[0].State != instanceRunning {
			notRunning = append(notRunning, t.ID)
		}
	}

	switch {
	case len(notFound) > 0:
		return invalidTarget("The instance ID '%s' is not valid", notFound[0])
	case len(notRunning) > 0:
		return invalidTarget("The following targets are not in a running state and cannot be registered: '%s'",
			strings.Join(notRunning, "', '"))
	}

	return nil
}

// validateIPTargets accepts a valid IP literal. Outside the private ranges the
// RegisterTargets docs allow (10/8, 100.64/10, 172.16/12, 192.168/16, plus the
// target group's VPC subnets, which are not checked here) the target must name
// AvailabilityZone=all.
func validateIPTargets(targets []driver.Target) error {
	for _, t := range targets {
		addr, err := netip.ParseAddr(t.ID)
		if err != nil {
			return invalidTarget("The IP address '%s' is not a valid IP address", t.ID)
		}

		if addr.Is4() && !isPrivateOrSharedIPv4(addr) && t.AvailabilityZone != azAll {
			return invalidTarget("The IP address '%s' is outside the VPC and the private ranges; "+
				"specify AvailabilityZone 'all' to register it", t.ID)
		}
	}

	return nil
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10") //nolint:gochecknoglobals // RFC 6598 constant.

func isPrivateOrSharedIPv4(a netip.Addr) bool {
	return a.IsPrivate() || sharedAddressSpace.Contains(a)
}

// validateLambdaTargets requires an existing function ARN; a lambda target
// group takes one target.
func (m *Mock) validateLambdaTargets(ctx context.Context, targets []driver.Target) error {
	if len(targets) > 1 {
		return cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonTooManyTargets,
			"You cannot register more than one target with a lambda target group")
	}

	if m.functionResolver == nil {
		return nil
	}

	for _, t := range targets {
		name, ok := lambdaFunctionName(t.ID)
		if !ok {
			return invalidTarget("The lambda function ARN '%s' is not valid", t.ID)
		}

		if _, err := m.functionResolver.GetFunction(ctx, name); err != nil {
			return invalidTarget("The lambda function '%s' does not exist", t.ID)
		}
	}

	return nil
}

// lambdaFunctionName extracts the function name from a Lambda function ARN
// (arn:aws:lambda:<region>:<acct>:function:<name>[:<qualifier>]).
func lambdaFunctionName(id string) (string, bool) {
	parts := strings.Split(id, ":")
	if len(parts) < 7 || parts[0] != "arn" || parts[2] != "lambda" || parts[5] != "function" || parts[6] == "" {
		return "", false
	}

	return parts[6], true
}

// validateALBTargets requires the id to be an existing application load
// balancer ARN.
func (m *Mock) validateALBTargets(targets []driver.Target) error {
	for _, t := range targets {
		lb, ok := m.lbs.Get(t.ID)
		if !ok || (lb.Type != "" && lb.Type != lbTypeApplication) {
			return invalidTarget("The ARN '%s' is not a valid application load balancer", t.ID)
		}
	}

	return nil
}
