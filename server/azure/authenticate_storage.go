package azure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// maxClockSkew is how far the date of a SharedKey request may be from the
// clock.
// https://learn.microsoft.com/en-us/rest/api/storageservices/authorize-with-shared-key#specifying-the-date-header
const maxClockSkew = 15 * time.Minute

// storageAudience is the resource of an Entra token for Azure Storage. A token
// may also name the endpoint of one account.
const storageAudience = "https://storage.azure.com"

// storageAccounts is the state the storage authenticators read: the accounts,
// their keys and the access policies of their containers.
type storageAccounts interface {
	storagedriver.AzureStorageAccounts
	storagedriver.StorageAccountKeys
	storagedriver.AzureBlobExtensions
	storagedriver.AccountServiceSettings
}

// accountAddress is a handler of a data plane, which knows how a
// request names its account: in the host or in the path. account is empty for
// the default account.
type accountAddress interface {
	Address(r *http.Request) (account, path string)
}

// storageAuthenticator checks the callers of one storage service: an account
// key, a shared access signature or an Entra token. A request without any of
// them may still read a public container.
type storageAuthenticator struct {
	service  azurestorage.Service
	tokens   iamdriver.AzureTokens
	accounts storageAccounts
	clock    config.Clock
}

// storageRequest is what a request to the storage data plane addresses.
type storageRequest struct {
	*http.Request
	account string
	// path is below the account, without a leading slash.
	path string
	q    url.Values
}

func addressOf(r *http.Request, c *server.Call) storageRequest {
	out := storageRequest{Request: r, path: r.URL.Path, q: r.URL.Query()}
	if h, ok := handlerAs[accountAddress](c); ok {
		out.account, out.path = h.Address(r)
	}

	out.path = strings.TrimPrefix(out.path, "/")

	return out
}

// accountName is the name of the account the caller signs for.
func (r *storageRequest) accountName() string {
	if r.account == "" {
		return storagedriver.AzureDefaultStorageAccount
	}

	return r.account
}

// container is the first segment of the path and rest what is below it.
func (r *storageRequest) container() (name, rest string) {
	name, rest, _ = strings.Cut(r.path, "/")

	return name, rest
}

// containerKey is the store key of the container.
func (r *storageRequest) containerKey() string {
	name, _ := r.container()

	return storagedriver.AzureContainerKey(r.account, name)
}

// Scope implements server.Authenticator. The window, the services and the
// permissions of a SAS hold with authentication off too; its signature is
// checked by Authenticate.
func (a storageAuthenticator) Scope(r *http.Request, c *server.Call) error {
	sas, ok := azurestorage.ParseSAS(r.URL.Query())
	if !ok || r.Header.Get("Authorization") != "" {
		return nil
	}

	req := addressOf(r, c)

	limits, err := a.limitsOf(&req, sas)
	if err != nil {
		return err
	}

	if err := checkWindow(limits, a.clock.Now()); err != nil {
		return err
	}

	parts := []storageRequest{req}
	if a.service == azurestorage.TableService && req.path == pathTableBatch {
		parts = batchParts(&req)
	}

	for i := range parts {
		if err := a.checkGrant(&parts[i], sas, limits.Permission); err != nil {
			return err
		}
	}

	return nil
}

// checkGrant checks that a SAS with the permissions sp allows r.
func (a storageAuthenticator) checkGrant(r *storageRequest, sas azurestorage.SAS, sp string) error {
	need := neededBy(a.service, r)

	if sas.Account() {
		return need.allowedByAccount(sas, a.service)
	}

	if need.accountSAS || (a.service == azurestorage.TableService && !strings.EqualFold(sas.Table(), tableOf(r.path))) {
		return cerrors.New(cerrors.PermissionDenied, "This request is not authorized to perform this operation.")
	}

	return need.allowedBy(sp)
}

// limitsOf returns the window and permissions of a SAS: its own, and those of
// the stored access policy it names.
func (a storageAuthenticator) limitsOf(r *storageRequest, sas azurestorage.SAS) (storagedriver.SignedIdentifier, error) {
	limits := storagedriver.SignedIdentifier{
		ID: sas.Identifier(), Start: sas.Start(), Expiry: sas.Expiry(), Permission: sas.Permission(),
	}
	if limits.ID == "" || a.accounts == nil || a.service == azurestorage.QueueService { // queues have no stored policies here
		return limits, nil
	}

	policies := a.policiesOf(r)

	i := slices.IndexFunc(policies, func(p storagedriver.SignedIdentifier) bool { return p.ID == limits.ID })
	if i < 0 {
		return limits, errStorageAuth("the stored access policy " + limits.ID + " does not exist.")
	}

	p := policies[i]
	limits.Start = firstSet(limits.Start, p.Start)
	limits.Expiry = firstSet(limits.Expiry, p.Expiry)
	limits.Permission = firstSet(limits.Permission, p.Permission)

	return limits, nil
}

func (a storageAuthenticator) policiesOf(r *storageRequest) []storagedriver.SignedIdentifier {
	if a.service == azurestorage.BlobService {
		_, policies, _ := a.accounts.ContainerAccessPolicy(r.Context(), r.containerKey())

		return policies
	}

	var policies []storagedriver.SignedIdentifier

	kind := storagedriver.AzureTableACLKind(tableOf(r.path))
	if doc, ok, err := a.accounts.AccountSetting(r.Context(), r.accountName(), kind); err == nil && ok {
		_ = json.Unmarshal(doc.Properties, &policies)
	}

	return policies
}

func firstSet(a, b string) string {
	if a != "" {
		return a
	}

	return b
}

// checkWindow refuses a SAS before its start and from its expiry on. A time that does
// not parse is no limit.
func checkWindow(limits storagedriver.SignedIdentifier, now time.Time) error {
	if t, ok := azurestorage.ParseSASTime(limits.Start); ok && now.Before(t) {
		return errStorageAuth("the SAS start time (st) is in the future.")
	}

	if t, ok := azurestorage.ParseSASTime(limits.Expiry); ok && !now.Before(t) {
		return errStorageAuth("the SAS expiry time (se) is in the past.")
	}

	return nil
}

// Authenticate implements server.Authenticator.
func (a storageAuthenticator) Authenticate(r *http.Request, c *server.Call) (context.Context, error) {
	if token, ok := bearerToken(r); ok {
		return bearerContext(r, a.tokens, token, storageAudience)
	}

	req := addressOf(r, c)

	if key, ok := azurestorage.ParseSharedKey(r); ok {
		return a.sharedKey(&req, key)
	}

	if r.Header.Get("Authorization") != "" {
		return nil, cerrors.New(cerrors.Unauthenticated, "Request is missing a Bearer authentication token")
	}

	if sas, ok := azurestorage.ParseSAS(r.URL.Query()); ok {
		return a.sas(&req, sas)
	}

	return a.anonymous(&req)
}

func (a storageAuthenticator) sharedKey(r *storageRequest, k azurestorage.SharedKey) (context.Context, error) {
	date, err := http.ParseTime(azurestorage.SignedDate(r.Request))
	if err != nil {
		return nil, errStorageAuth("the date header is missing or malformed.")
	}

	if age := a.clock.Now().Sub(date); age > maxClockSkew || age < -maxClockSkew {
		return nil, errStorageAuth("the date header is too far from the server time.")
	}

	if k.Account != r.accountName() || !a.anyKey(r, func(key string) bool { return k.Signs(r.Request, a.service, key) }) {
		return nil, errStorageAuth("the MAC signature found in the HTTP request is not the same as any computed signature.")
	}

	return withStorageCaller(r, k.Account), nil
}

func (a storageAuthenticator) sas(r *storageRequest, sas azurestorage.SAS) (context.Context, error) {
	if sas.UserDelegated() {
		return nil, errStorageAuth("cloudemu issues no user delegation keys.")
	}

	sas.Resource = azurestorage.CanonicalizedResource(a.service, r.accountName(), a.signedPath(r, sas))

	if !a.anyKey(r, func(key string) bool { return sas.SignedWith(a.service, r.accountName(), key) }) {
		return nil, errStorageAuth("signature did not match.")
	}

	return withStorageCaller(r, r.accountName()), nil
}

// signedPath is the path a service SAS signs: the container or the blob, the
// queue, or the table in lower case.
func (a storageAuthenticator) signedPath(r *storageRequest, sas azurestorage.SAS) string {
	container, _ := r.container()

	switch {
	case a.service == azurestorage.TableService:
		return strings.ToLower(sas.Table())
	case a.service == azurestorage.QueueService, sas.OnContainer():
		return container
	}

	return r.path
}

// anyKey reports whether signed holds for a key of the account the request
// addresses. An account that does not exist has none.
func (a storageAuthenticator) anyKey(r *storageRequest, signed func(key string) bool) bool {
	if a.accounts == nil {
		return false
	}

	if _, err := a.accounts.GetStorageAccount(r.Context(), r.accountName()); err != nil {
		return false
	}

	keys, err := a.accounts.ListStorageAccountKeys(r.Context(), r.accountName())

	return err == nil && slices.ContainsFunc(keys, func(k storagedriver.AccountKey) bool { return signed(k.Value) })
}

// The public access levels of a container.
const (
	publicContainer = "container"
	publicBlob      = "blob"
)

// anonymous lets a request without credentials read a public container. Azure
// answers any other anonymous read as if the resource did not exist.
// https://learn.microsoft.com/en-us/azure/storage/blobs/anonymous-read-access-configure
func (a storageAuthenticator) anonymous(r *storageRequest) (context.Context, error) {
	container, blob := r.container()

	if a.service != azurestorage.BlobService || container == "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return nil, cerrors.NewReason(cerrors.Unauthenticated, azurestorage.ReasonNoCredentials,
			"Server failed to authenticate the request. Please refer to the information in the www-authenticate header.")
	}

	level := ""
	if a.accounts != nil {
		level, _, _ = a.accounts.ContainerAccessPolicy(r.Context(), r.containerKey())
	}

	if level == publicContainer || (level == publicBlob && blob != "") {
		return authctx.WithCaller(r.Context(), authctx.Caller{Cloud: cloudName, Kind: authctx.KindAnonymous}), nil
	}

	return nil, cerrors.NewReason(cerrors.NotFound, azurestorage.ReasonResourceNotFound, "The specified resource does not exist.")
}

// withStorageCaller names the storage account as the caller: a key belongs to
// the account and to no user.
func withStorageCaller(r *storageRequest, account string) context.Context {
	return authctx.WithCaller(r.Context(), authctx.Caller{Cloud: cloudName, Kind: authctx.KindApp, ID: account, Display: account})
}

func errStorageAuth(why string) error {
	return cerrors.New(cerrors.Unauthenticated, "Server failed to authenticate the request: "+why)
}
