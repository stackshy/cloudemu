package azure

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/azure/acr"
	"github.com/stackshy/cloudemu/v2/server/azure/blobstorage"
	"github.com/stackshy/cloudemu/v2/server/azure/cosmosdb"
	eventgridsrv "github.com/stackshy/cloudemu/v2/server/azure/eventgrid"
	keyvaultsrv "github.com/stackshy/cloudemu/v2/server/azure/keyvault"
	"github.com/stackshy/cloudemu/v2/server/azure/queue"
	"github.com/stackshy/cloudemu/v2/server/azure/tablestorage"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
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
	dataPlane := dataPlaneScope{kinds: dataPlaneKinds(), members: dataPlaneMembers(d)}

	return server.Gates{
		Cloud:          cloudName,
		Clock:          d.Clock,
		Codec:          azurearm.ARM,
		EnforceAuth:    d.EnforceAuth,
		DefaultAuth:    authBearer,
		Authenticators: newAuthenticators(d, dataPlane),
		Admit:          newVersionAdmitter(d.RPRegistration),
		Scope:          newScopeResolver(dataPlane),
		Authorize:      server.AuthorizationNotModeled{Deferral: "D1-def-authz"},
		Containers:     newContainerChecker(d.Subscriptions, w.providers, w.rg),
		Locks:          newLockChecker(w.locks),
		Audit:          newActivityLog(recorder),
	}
}

// newAuthenticators returns the adapter of every scheme. A data plane with
// credentials of its own has its own one.
func newAuthenticators(d *Drivers, dataPlane dataPlaneScope) map[server.AuthScheme]server.Authenticator {
	accounts, _ := d.BlobStorage.(storageAccounts)
	cosmos, _ := d.CosmosDB.(cosmosAccounts)
	registry, _ := d.ACR.(crdriver.AzureRegistryTokens)

	storage := func(svc azurestorage.Service) storageAuthenticator {
		return storageAuthenticator{service: svc, tokens: d.Tokens, accounts: accounts, clock: d.Clock, enforce: d.EnforceAuth}
	}

	return map[server.AuthScheme]server.Authenticator{
		authBearer:              newBearerAuthenticator(d.Tokens),
		blobstorage.AuthScheme:  storage(azurestorage.BlobService),
		queue.AuthScheme:        storage(azurestorage.QueueService),
		tablestorage.AuthScheme: storage(azurestorage.TableService),
		cosmosdb.AuthScheme:     cosmosAuthenticator{tokens: d.Tokens, accounts: cosmos, dataPlane: dataPlane, clock: d.Clock},
		keyvaultsrv.AuthScheme:  vaultAuthenticator{tokens: d.Tokens},
		eventgridsrv.AuthScheme: eventGridAuthenticator{tokens: d.Tokens, dataPlane: dataPlane, clock: d.Clock},
		acr.AuthScheme: registryAuthenticator{
			registry: registry,
			entra: func(r *http.Request, token string) (context.Context, error) {
				return bearerAuthenticator{tokens: d.Tokens, audiences: registryAudiences(), token: token}.Authenticate(r, nil)
			},
		},
	}
}
