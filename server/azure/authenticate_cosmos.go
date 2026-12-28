package azure

import (
	"context"
	"net/http"
	"slices"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/azure/cosmosaccount"
	"github.com/stackshy/cloudemu/v2/server/azure/cosmosdb"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// cosmosAudience is the resource of an Entra token for Cosmos DB. A token may
// also name the endpoint of the account.
const cosmosAudience = "https://cosmos.azure.com"

// cosmosAccounts is the part of the database driver that holds the accounts.
type cosmosAccounts interface {
	TableAttributes(ctx context.Context, account string) (dbdriver.AccountAttributes, error)
}

// cosmosAuthenticator checks the callers of the Cosmos DB data plane: a token
// signed with a master key of the account, or an Entra token.
type cosmosAuthenticator struct {
	tokens    iamdriver.AzureTokens
	accounts  cosmosAccounts
	dataPlane dataPlaneScope
	clock     config.Clock
}

// Scope implements server.Authenticator: a Cosmos token carries no limits of
// its own.
func (cosmosAuthenticator) Scope(*http.Request, *server.Call) error { return nil }

// Authenticate implements server.Authenticator.
func (a cosmosAuthenticator) Authenticate(r *http.Request, c *server.Call) (context.Context, error) {
	entra := bearerAuthenticator{tokens: a.tokens, audiences: []string{cosmosAudience}}
	if _, ok := bearerToken(r); ok {
		return entra.Authenticate(r, c)
	}

	token, ok := azurearm.ParseCosmosToken(r)
	if !ok {
		return nil, cerrors.New(cerrors.Unauthenticated, "Required Header authorization is missing. "+
			"Ensure a valid Authorization token is passed.")
	}

	switch token.Type {
	case azurearm.CosmosEntraToken:
		if entra.token = token.Signature; entra.token == "" {
			return nil, errCosmosKey()
		}

		return entra.Authenticate(r, c)
	case azurearm.CosmosMasterToken:
		return a.masterKey(r, c, token)
	}

	return nil, cerrors.New(cerrors.Unauthenticated, "The input authorization token can't serve the request: "+
		"cloudemu issues no resource tokens.")
}

func (a cosmosAuthenticator) masterKey(r *http.Request, c *server.Call, token azurearm.CosmosToken) (context.Context, error) {
	if err := a.checkDate(r); err != nil {
		return nil, err
	}

	account, path := a.addressOf(r, c)

	attrs, err := a.accounts.TableAttributes(r.Context(), account)
	if account == "" || err != nil {
		return nil, errCosmosKey()
	}

	if attrs.DisableLocalAuth {
		return nil, cerrors.New(cerrors.Unauthenticated, "Local Authorization is disabled. Use an AAD token to authorize all requests.")
	}

	signed := func(key string) bool { return token.SignedWith(key, r, path) }
	readWrite, readOnly := cosmosaccount.MasterKeys(account, &attrs)

	if slices.ContainsFunc(readOnly, signed) {
		if !isRead(r.Method) && !cosmosdb.IsQuery(r) {
			return nil, cerrors.New(cerrors.PermissionDenied, "The given request ["+r.Method+" "+path+
				"] cannot be authorized by a read-only key.")
		}
	} else if !slices.ContainsFunc(readWrite, signed) {
		return nil, errCosmosKey()
	}

	return authctx.WithCaller(r.Context(), authctx.Caller{Cloud: cloudName, Kind: authctx.KindApp, ID: account, Display: account}), nil
}

// checkDate refuses a call whose date is missing or too far from now.
func (a cosmosAuthenticator) checkDate(r *http.Request) error {
	date, err := http.ParseTime(r.Header.Get("X-Ms-Date"))
	if err != nil {
		return cerrors.New(cerrors.Unauthenticated, "The input date header is invalid format. Please pass in RFC 1123 style date format.")
	}

	if age := a.clock.Now().Sub(date); age > maxClockSkew || age < -maxClockSkew {
		return cerrors.New(cerrors.PermissionDenied, "The authorization token is not valid at the current time. "+
			"Please provide a valid token by verifying the server time.")
	}

	return nil
}

// addressOf returns the account a call names, in its host or its path, and the
// path below it.
func (a cosmosAuthenticator) addressOf(r *http.Request, c *server.Call) (account, path string) {
	h, ok := handlerAs[accountAddress](c)
	if !ok {
		return "", r.URL.Path
	}

	if p, ok := a.dataPlane.parent(c.Route, r); ok {
		r = r.WithContext(scope.WithDataPlane(r.Context(), p))
	}

	return h.Address(r)
}

func errCosmosKey() error {
	return cerrors.New(cerrors.Unauthenticated, "The input authorization token can't serve the request. "+
		"The wrong key is being used or the expected payload is not built as per the protocol.")
}
