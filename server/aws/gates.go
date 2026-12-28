package aws

import (
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/aws/ecr"
	"github.com/stackshy/cloudemu/v2/server/aws/s3"
)

// authSigV4 is the scheme of every route that names none: AWS Signature
// Version 4.
const authSigV4 server.AuthScheme = "sigv4"

// newGates returns AWS's adapters for the stages of the pipeline over regions,
// whose default region d serves. The region scope always applies; EnforceAuth
// turns on signatures and IAM.
func newGates(d *Drivers, regions *RegionSet) server.Gates {
	normalizers := []server.Normalizer{NormalizeQueryForm, s3.NormalizePostObject(d.Clock), regions.address}
	if d.EnforceAuth {
		normalizers = append([]server.Normalizer{keepSignedBody}, normalizers...)
	}

	return server.Gates{
		Cloud:       cloudName,
		Clock:       d.Clock,
		Codec:       unroutedCodec{},
		Router:      regions.router,
		Normalizers: normalizers,
		EnforceAuth: d.EnforceAuth,
		DefaultAuth: authSigV4,
		Authenticators: map[server.AuthScheme]server.Authenticator{
			authSigV4:     newSigV4Authenticator(d, d.authorizer()),
			ecr.AuthBasic: newECRAuthenticator(d, regions),
		},
		Admit:      server.NoAdmission{},
		Scope:      newScopeResolver(regions),
		Authorize:  newAuthorizer(d, d.authorizer(), regions),
		Containers: server.NoContainers{},
		Locks:      server.NoLocks{},
		Audit:      resultSink{events: newEventLog(regions)},
	}
}
