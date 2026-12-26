package oci

import (
	"fmt"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// cloudName names the cloud in the gates and in callers.
const cloudName = "oci"

// authSignature is the scheme of every route: an OCI request signature.
const authSignature server.AuthScheme = "oci-signature"

// newGates returns OCI's adapters for the stages of the pipeline. The handlers
// check the compartment of a call themselves, since a request names it in its
// body or its query.
func newGates(d *Drivers) server.Gates {
	return server.Gates{
		Cloud:       cloudName,
		Clock:       d.Clock,
		Codec:       ocirest.OCI,
		EnforceAuth: d.EnforceAuth,
		DefaultAuth: authSignature,
		Authenticators: map[server.AuthScheme]server.Authenticator{
			authSignature: newSignatureAuthenticator(signingKeys(d), d.AdminToken, d.Clock),
		},
		Admit:      server.NoAdmission{},
		Scope:      newScopeResolver(),
		Authorize:  server.AuthorizationNotModeled{Deferral: "D1-def-authz"},
		Containers: server.NoContainers{},
		Locks:      server.NoLocks{},
		Audit:      server.NoAudit{Deferral: "D1-def-audit"},
	}
}

// signingKeys returns the API keys signatures are checked with. It panics when
// EnforceAuth is on and d.Identity holds none.
func signingKeys(d *Drivers) iamdriver.OCIAPIKeys {
	keys, ok := d.Identity.(iamdriver.OCIAPIKeys)
	if !ok && d.EnforceAuth {
		panic(fmt.Sprintf("oci: EnforceAuth needs Drivers.Identity (%T) to implement iam driver.OCIAPIKeys to verify signatures", d.Identity))
	}

	return keys
}
