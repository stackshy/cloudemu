package azure

import (
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// cloudName names the cloud in the gates and in callers.
const cloudName = "azure"

// authBearer is the scheme of ARM and of every route that names no other: a
// bearer token of the tenant.
const authBearer server.AuthScheme = "aad-bearer"

// newGates returns Azure's adapters for the stages of the pipeline. The
// provider holds every rule; an adapter reads the request and asks it.
func newGates(d *Drivers, w *wiring) server.Gates {
	recorder, _ := d.Monitor.(mondriver.ActivityLogRecorder)

	return server.Gates{
		Cloud:          cloudName,
		Clock:          d.Clock,
		Codec:          azurearm.ARM,
		EnforceAuth:    d.EnforceAuth,
		DefaultAuth:    authBearer,
		Authenticators: map[server.AuthScheme]server.Authenticator{authBearer: newBearerAuthenticator(d.Tokens)},
		Admit:          newVersionAdmitter(d.RPRegistration),
		Scope:          newScopeResolver(dataPlaneScope{kinds: dataPlaneKinds(), members: dataPlaneMembers(d)}),
		Authorize:      server.AuthorizationNotModeled{Deferral: "D1-def-authz"},
		Containers:     newContainerChecker(d.Subscriptions, w.providers, w.rg),
		Locks:          newLockChecker(w.locks),
		Audit:          newActivityLog(recorder),
	}
}
