package aws

import (
	"github.com/stackshy/cloudemu/v2/server"
	cloudtraildriver "github.com/stackshy/cloudemu/v2/services/cloudtrail/driver"
)

// authSigV4 is the scheme of every route: AWS Signature Version 4.
const authSigV4 server.AuthScheme = "sigv4"

// newGates returns AWS's adapters for the stages of the pipeline. The region
// scope always applies; EnforceAuth turns on signatures and IAM.
func newGates(d *Drivers, sets *authzSets) server.Gates {
	normalizers := []server.Normalizer{NormalizeQueryForm}
	if d.EnforceAuth {
		normalizers = []server.Normalizer{keepSignedBody, NormalizeQueryForm}
	}

	recorder, _ := d.CloudTrail.(cloudtraildriver.EventRecorder)

	return server.Gates{
		Cloud:          cloudName,
		Clock:          d.Clock,
		Codec:          unroutedCodec{},
		Pick:           newQueryRouter(sets.query).route,
		Normalizers:    normalizers,
		EnforceAuth:    d.EnforceAuth,
		DefaultAuth:    authSigV4,
		Authenticators: map[server.AuthScheme]server.Authenticator{authSigV4: newSigV4Authenticator(d, d.authorizer())},
		Admit:          server.NoAdmission{},
		Scope:          newScopeResolver(),
		Authorize:      newAuthorizer(d, d.authorizer(), sets),
		Containers:     server.NoContainers{},
		Locks:          server.NoLocks{},
		Audit:          newEventLog(recorder),
	}
}
