package route53resolver

import (
	"fmt"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

const (
	directionOutbound   = "OUTBOUND"
	directionDelegation = "INBOUND_DELEGATION"

	maxEndpointIPs = 20

	ruleTypeForward  = "FORWARD"
	ruleTypeSystem   = "SYSTEM"
	ruleTypeDelegate = "DELEGATE"

	actionBlock     = "BLOCK"
	blockRespNoData = "NODATA"

	minFirewallRulePriority = 1
)

func invalidArg(format string, args ...any) error {
	return errors.Newf(errors.InvalidArgument, format, args...)
}

// inUse reports a delete that is blocked by a dependent resource, which real
// Route 53 Resolver surfaces as ResourceInUseException.
func inUse(format string, args ...any) error {
	return driver.NewTypedError(driver.ExceptionResourceInUse, errors.FailedPrecondition, fmt.Sprintf(format, args...))
}

// conflict reports a delete blocked by a dependent resource on operations whose
// API reference lists ConflictException rather than ResourceInUseException.
func conflict(format string, args ...any) error {
	return driver.NewTypedError(driver.ExceptionConflict, errors.FailedPrecondition, fmt.Sprintf(format, args...))
}

func validationErr(format string, args ...any) error {
	return driver.NewTypedError(driver.ExceptionValidation, errors.InvalidArgument, fmt.Sprintf(format, args...))
}

func validateEndpointInput(in *driver.CreateResolverEndpointInput) error {
	switch in.Direction {
	case directionInbound, directionOutbound, directionDelegation:
	default:
		return invalidArg("Direction must be one of INBOUND, OUTBOUND, INBOUND_DELEGATION, got %q", in.Direction)
	}

	if n := len(in.IPAddresses); n < minEndpointIPs || n > maxEndpointIPs {
		return invalidArg("IpAddresses must contain between %d and %d items, got %d", minEndpointIPs, maxEndpointIPs, n)
	}

	if len(in.SecurityGroupIDs) == 0 {
		return invalidArg("SecurityGroupIds must contain at least one security group")
	}

	return nil
}

// validateRuleInput checks the rule type and the fields each type requires.
// Caller holds m.mu.
func (m *Mock) validateRuleInput(in *driver.CreateResolverRuleInput) error {
	switch in.RuleType {
	case ruleTypeForward:
		if len(in.TargetIPs) == 0 {
			return invalidArg("TargetIps is required for a FORWARD rule")
		}
	case ruleTypeDelegate:
		if len(in.TargetIPs) > 0 {
			return invalidArg("TargetIps must not be provided for a DELEGATE rule")
		}
	case ruleTypeSystem:
	default:
		return invalidArg("RuleType must be one of FORWARD, SYSTEM, DELEGATE, got %q", in.RuleType)
	}

	if in.ResolverEndpointID != "" && !m.endpoints.Has(in.ResolverEndpointID) {
		return notFound(in.ResolverEndpointID)
	}

	return nil
}

// validateQLCDestination requires the destination to be an S3, CloudWatch Logs
// or Kinesis Data Firehose ARN.
func validateQLCDestination(arn string) error {
	if !strings.HasPrefix(arn, "arn:") || strings.Count(arn, ":") < 5 {
		return invalidArg("DestinationArn %q is not a valid ARN", arn)
	}

	for _, svc := range []string{":s3:", ":logs:", ":firehose:"} {
		if strings.Contains(arn, svc) {
			return nil
		}
	}

	return invalidArg("DestinationArn must be an S3 bucket, CloudWatch Logs log group or Firehose delivery stream ARN")
}

// validateFirewallRule checks priority range and uniqueness within the group.
// selfKey is the rule's own key on update (empty on create) so it doesn't
// collide with itself. Caller holds m.mu.
func (m *Mock) validateFirewallRule(in *driver.FirewallRuleInput, selfKey string) error {
	if in.Priority < minFirewallRulePriority {
		return validationErr("Priority must be a positive integer, got %d", in.Priority)
	}

	for key, r := range m.fwRules.All() {
		if key != selfKey && r.FirewallRuleGroupID == in.FirewallRuleGroupID && r.Priority == in.Priority {
			return validationErr("Priority %d is already used by another rule in firewall rule group %q",
				in.Priority, in.FirewallRuleGroupID)
		}
	}

	return nil
}
