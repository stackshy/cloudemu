package azure

import (
	"context"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/azure/acr"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// registryAudiences are the resources of an Entra token a registry exchanges:
// the registry's own, which the SDKs ask for, and the Resource Manager's, which
// the Azure CLI uses.
func registryAudiences() []string {
	return []string{
		"https://containerregistry.azure.net", "https://management.azure.com", "https://management.core.windows.net",
	}
}

// registryAuthenticator checks the callers of a container registry: an access
// token the registry issued, and at its token endpoints the token the caller
// gives for a new one.
type registryAuthenticator struct {
	registry crdriver.AzureRegistryTokens
	// entra checks the Entra token of an exchange.
	entra func(r *http.Request, token string) (context.Context, error)
}

// Scope implements server.Authenticator. The SDK sends its first call without
// a token and without its body, and expects a 401, so that answer is there
// with authentication off too.
func (registryAuthenticator) Scope(r *http.Request, _ *server.Call) error {
	if r.Header.Get("Authorization") != "" {
		return nil
	}

	if _, ok := acr.ParseTokenRequest(r); ok {
		return nil
	}

	return errRegistryAuth()
}

// Authenticate implements server.Authenticator.
func (a registryAuthenticator) Authenticate(r *http.Request, _ *server.Call) (context.Context, error) {
	req, ok := acr.ParseTokenRequest(r)
	if ok && req.Exchange && req.Token != "" {
		return a.entra(r, req.Token)
	}

	if a.registry == nil {
		return nil, errRegistryAuth()
	}

	var (
		holder crdriver.AzureTokenHolder
		err    error
	)

	if ok {
		holder, err = a.registry.VerifyRefreshToken(r.Context(), req.Token)
	} else {
		token, _ := bearerToken(r)
		holder, err = a.registry.VerifyAccessToken(r.Context(), token)
	}

	if err != nil {
		return nil, errRegistryAuth()
	}

	ctx := authctx.WithAzurePrincipal(r.Context(),
		authctx.AzurePrincipal{ObjectID: holder.ObjectID, AppID: holder.AppID, TenantID: holder.TenantID})

	return authctx.WithCaller(ctx, callerOf(holder.ObjectID, holder.AppID)), nil
}

func errRegistryAuth() error {
	return cerrors.New(cerrors.Unauthenticated, "authentication required")
}
