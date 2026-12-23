package azure

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/azure/providers"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

// newRegistrationGate refuses a create, update or action on a resource whose
// provider namespace the subscription has unregistered, with the 409
// MissingSubscriptionRegistration ARM returns, see
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/troubleshooting/error-register-resource-provider.
// Reads and deletes pass. The rule itself (including registration on first
// use) lives in providers/azure/rpregistration.
func newRegistrationGate(p *providers.Handler) preDispatch {
	return func(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodDelete ||
			!isControlPlane(r.URL.Path) {
			return r, true
		}

		rp, ok := azurearm.ParsePath(r.URL.Path)
		if !ok || rp.Provider == "" || isRegistrationFree(rp.Provider) || isRegistrationAction(r.URL.Path) {
			return r, true
		}

		if ok, msg := p.AdmitWrite(rp.Subscription, rp.Provider); !ok {
			azurearm.WriteError(w, http.StatusConflict, "MissingSubscriptionRegistration", msg)
			return r, false
		}

		return r, true
	}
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

// namespaceInUse reports whether the inventory holds a resource of namespace,
// read off each resource's ARM id. The emulator serves one estate under the
// caller's subscription, so the subscription is not compared.
func namespaceInUse(engine *resourcediscovery.Engine) func(r *http.Request, sub, namespace string) bool {
	return func(r *http.Request, _, namespace string) bool {
		all, err := engine.ListAll(r.Context())
		if err != nil {
			return false
		}

		marker := "/providers/" + strings.ToLower(namespace) + "/"

		for i := range all {
			if strings.Contains(strings.ToLower(all[i].ARN), marker) {
				return true
			}
		}

		return false
	}
}
