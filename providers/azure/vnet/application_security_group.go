package vnet

import (
	"cmp"
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Compile-time check that Mock serves the Azure application-security-group surface.
var _ driver.AzureApplicationSecurityGroups = (*Mock)(nil)

// asgKey composes the store key from the ARM addressing pair. Resource-group
// names are case-insensitive in Azure, so it is lower-cased; the ASG name is
// preserved as-is, mirroring nicKey.
func asgKey(sub, resourceGroup, name string) string {
	return scope.ARMKey(sub, groupKey(resourceGroup, name))
}

// PutAzureApplicationSecurityGroup creates or replaces an ASG in place, keyed by
// (resourceGroup, name), so a repeat createOrUpdate PUT updates rather than
// duplicating.
//
//cloudemu:operation arm
func (m *Mock) PutAzureApplicationSecurityGroup(
	ctx context.Context, asg driver.AzureApplicationSecurityGroup,
) driver.AzureApplicationSecurityGroup {
	stored := cloneASG(asg)
	stored.Subscription = cmp.Or(asg.Subscription, m.subOf(ctx, m.azureASGs, groupKey(asg.ResourceGroup, asg.Name)))
	m.azureASGs.Set(asgKey(stored.Subscription, asg.ResourceGroup, asg.Name), stored)

	return cloneASG(stored)
}

// GetAzureApplicationSecurityGroup returns the ASG identified by (resourceGroup, name).
func (m *Mock) GetAzureApplicationSecurityGroup(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureApplicationSecurityGroup, bool) {
	asg, ok := m.azureASGs.Get(asgKey(m.subOf(ctx, m.azureASGs, groupKey(resourceGroup, name)), resourceGroup, name))
	if !ok {
		return driver.AzureApplicationSecurityGroup{}, false
	}

	return cloneASG(asg), true
}

// FindAzureApplicationSecurityGroup returns the security group identified by (resourceGroup, name) or NotFound.
//
//cloudemu:name GetAzureApplicationSecurityGroup
func (m *Mock) FindAzureApplicationSecurityGroup(
	ctx context.Context, resourceGroup, name string,
) (driver.AzureApplicationSecurityGroup, error) {
	v, ok := m.GetAzureApplicationSecurityGroup(ctx, resourceGroup, name)

	return v, foundNamed(ok, "application security group", name)
}

// DeleteAzureApplicationSecurityGroup removes the ASG, reporting whether it existed.
//
//cloudemu:operation arm
func (m *Mock) DeleteAzureApplicationSecurityGroup(ctx context.Context, resourceGroup, name string) bool {
	sub := m.subOf(ctx, m.azureASGs, groupKey(resourceGroup, name))
	defer m.Extensions().Deleted(ctx, nil, sub, resourceGroup, "Microsoft.Network/applicationSecurityGroups", name)

	return m.azureASGs.Delete(asgKey(sub, resourceGroup, name))
}

// ListAzureApplicationSecurityGroups returns the ASGs in a resource group, or all
// when resourceGroup is empty (subscription-wide list), ordered by key.
func (m *Mock) ListAzureApplicationSecurityGroups(
	ctx context.Context, resourceGroup string,
) []driver.AzureApplicationSecurityGroup {
	out := make([]driver.AzureApplicationSecurityGroup, 0)

	for _, asg := range m.azureASGs.SortedValues() {
		if resourceGroup != "" && !strings.EqualFold(asg.ResourceGroup, resourceGroup) || !scope.Lists(ctx, asg.Subscription) {
			continue
		}

		out = append(out, cloneASG(asg))
	}

	return out
}

// cloneASG deep-copies the tag map so stored and returned values never alias a
// caller's map.
func cloneASG(asg driver.AzureApplicationSecurityGroup) driver.AzureApplicationSecurityGroup {
	out := driver.AzureApplicationSecurityGroup{
		Name:          asg.Name,
		Subscription:  asg.Subscription,
		ResourceGroup: asg.ResourceGroup,
		Location:      cmp.Or(asg.Location, defaultLocation),
	}
	if len(asg.Tags) > 0 {
		out.Tags = copyTags(asg.Tags)
	}

	return out
}
