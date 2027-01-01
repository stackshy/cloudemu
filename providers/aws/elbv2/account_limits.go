package elbv2

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// DescribeAccountLimits reports the default account quotas. Names are the ones
// the AWS CLI reference prints for `aws elbv2 describe-account-limits`
// (https://docs.aws.amazon.com/cli/latest/reference/elbv2/describe-account-limits.html)
// and values are the defaults on the ALB, NLB and GWLB quota pages:
// https://docs.aws.amazon.com/elasticloadbalancing/latest/application/load-balancer-limits.html
// https://docs.aws.amazon.com/elasticloadbalancing/latest/network/load-balancer-limits.html
// https://docs.aws.amazon.com/elasticloadbalancing/latest/gateway/quotas-limits.html
func (*Mock) DescribeAccountLimits(_ context.Context) ([]driver.AccountLimit, error) {
	return []driver.AccountLimit{
		{Name: "target-groups", Max: "3000"},
		{Name: "targets-per-application-load-balancer", Max: "1000"},
		{Name: "listeners-per-application-load-balancer", Max: "50"},
		{Name: "rules-per-application-load-balancer", Max: "100"},
		{Name: "network-load-balancers", Max: "50"},
		{Name: "targets-per-network-load-balancer", Max: "3000"},
		{Name: "targets-per-availability-zone-per-network-load-balancer", Max: "500"},
		{Name: "listeners-per-network-load-balancer", Max: "50"},
		{Name: "condition-values-per-alb-rule", Max: "5"},
		{Name: "condition-wildcards-per-alb-rule", Max: "6"},
		{Name: "target-groups-per-application-load-balancer", Max: "100"},
		{Name: "target-groups-per-action-on-application-load-balancer", Max: "5"},
		{Name: "target-groups-per-action-on-network-load-balancer", Max: "5"},
		{Name: "certificates-per-application-load-balancer", Max: "25"},
		{Name: "certificates-per-network-load-balancer", Max: "25"},
		{Name: "targets-per-target-group", Max: "1000"},
		{Name: "network-load-balancer-enis-per-vpc", Max: "1200"},
		{Name: "application-load-balancers", Max: "50"},
		{Name: "gateway-load-balancers", Max: "100"},
		{Name: "gateway-load-balancers-per-vpc", Max: "100"},
		{Name: "geneve-target-groups", Max: "100"},
		{Name: "targets-per-availability-zone-per-gateway-load-balancer", Max: "300"},
	}, nil
}
