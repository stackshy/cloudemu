package scope

import "strings"

// VisibleIn reports whether an Azure resource recorded under s is reachable
// under f, the subscription and resource group of a request. It is Matches with
// ARM's rule that names ignore case: an unscoped resource is visible
// everywhere, and an empty resource group spans the subscription.
func (s Scope) VisibleIn(f Scope) bool {
	if s.IsZero() || f.IsZero() {
		return true
	}

	if f.ResourceGroup == "" {
		return strings.EqualFold(s.Subscription, f.Subscription)
	}

	return s.InResourceGroup(f.Subscription, f.ResourceGroup)
}
