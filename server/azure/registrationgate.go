package azure

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/providers"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// newRegistrationGate refuses a create, update or action on a resource whose
// provider namespace the subscription has unregistered, with the 409
// MissingSubscriptionRegistration ARM returns, see
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/troubleshooting/error-register-resource-provider.
// Reads and deletes pass. The rule itself (including registration on first
// use) lives in providers/azure/rpregistration. Without a providers handler there
// is no gate.
func newRegistrationGate(p *providers.Handler, resolve resolver) preDispatch {
	if p == nil {
		return nil
	}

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
			return refuse(w, r, resolve, cerrors.NewReason(cerrors.FailedPrecondition, azurearm.ReasonNotRegistered, msg))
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
