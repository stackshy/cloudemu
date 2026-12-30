package azure

import "strings"

// needsRegistration reports whether a call of operation on a resource in
// namespace needs that namespace registered with the subscription. Reads and
// deletes do not, see
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/troubleshooting/error-register-resource-provider.
// The rule itself (including registration on first use) lives in
// providers/azure/rpregistration.
func needsRegistration(operation, namespace, urlPath string) bool {
	switch verbOf(operation) {
	case verbRead, verbDelete:
		return false
	}

	return namespace != "" && !isRegistrationFree(namespace) && !isRegistrationAction(urlPath)
}

// isRegistrationFree reports the namespaces every subscription always has
// registered: resource groups, deployments, tags and locks never need one.
func isRegistrationFree(ns string) bool {
	return strings.EqualFold(ns, "Microsoft.Resources") || strings.EqualFold(ns, "Microsoft.Authorization")
}

// isRegistrationAction reports POST /subscriptions/{s}/providers/{ns}/register
// or /unregister, which must reach an unregistered namespace.
func isRegistrationAction(urlPath string) bool {
	p := strings.Split(strings.Trim(strings.ToLower(urlPath), "/"), "/")

	const actionParts = 5

	return len(p) == actionParts && p[2] == segProviders && (p[4] == segRegister || p[4] == segUnregister)
}
