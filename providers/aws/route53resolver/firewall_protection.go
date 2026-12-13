package route53resolver

import "github.com/stackshy/cloudemu/v2/services/route53resolver/driver"

// mutationProtected is the error for changing or removing an association whose
// MutationProtection is ENABLED. The API reference for
// DisassociateFirewallRuleGroup and UpdateFirewallRuleGroupAssociation names no
// error for this case; ConflictException ("requested state transition isn't
// valid") is the closest documented one and is a best guess.
func mutationProtected(assocID string) error {
	return conflict("firewall rule group association %q has mutation protection enabled", assocID)
}

// checkAssocMutable rejects an update that changes Name or Priority while the
// association is protected. Setting MutationProtection to DISABLED is always
// allowed, alone or alongside other changes: the AWS docs give no rule for the
// combined request, so protection is judged against the state the request
// leaves behind (best guess).
func checkAssocMutable(a *driver.FirewallRuleGroupAssociation, in *driver.UpdateFirewallRuleGroupAssociationInput) error {
	if a.MutationProtection != mutationProtectionEnabled {
		return nil
	}

	if in.MutationProtection != nil && *in.MutationProtection != mutationProtectionEnabled {
		return nil
	}

	nameChanges := in.Name != nil && *in.Name != a.Name
	priorityChanges := in.Priority != nil && *in.Priority != a.Priority

	if nameChanges || priorityChanges {
		return mutationProtected(a.ID)
	}

	return nil
}
