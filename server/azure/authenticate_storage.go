package azure

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	"github.com/stackshy/cloudemu/v2/server/azure/queue"
	"github.com/stackshy/cloudemu/v2/server/azure/tablestorage"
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
	storagedriver.BucketAttributes
	HeadObject(ctx context.Context, bucket, key string) (*storagedriver.ObjectInfo, error)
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
	// enforce adds the limits a SAS only has under --enforce-auth: the access
	// policies, the key range, blob tags and overwrites.
	enforce bool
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
	sas, ok := azurestorage.RequestSAS(r)
	if !ok {
		return nil
	}

	req := addressOf(r, c)

	return a.checkLimits(&req, sas)
}

// checkLimits checks that r is within the window and the grants of a SAS.
func (a storageAuthenticator) checkLimits(r *storageRequest, sas azurestorage.SAS) error {
	limits, err := a.limitsOf(r, sas)
	if err != nil {
		return err
	}

	if err := checkWindow(limits, a.clock.Now()); err != nil {
		return err
	}

	return a.checkGrant(r, sas, limits.Permission)
}

// checkGrant checks that a SAS with the permissions sp allows r. Only the
// account key and Entra tokens read or write an access policy.
// https://learn.microsoft.com/en-us/rest/api/storageservices/set-container-acl#authorization
func (a storageAuthenticator) checkGrant(r *storageRequest, sas azurestorage.SAS, sp string) error {
	if a.enforce && r.q.Get("comp") == compACL {
		return errNotAuthorized()
	}

	if a.service == azurestorage.TableService && r.path == pathTableBatch {
		return a.checkBatch(r, sas, sp)
	}

	if err := a.allows(a.neededBy(r), tableOf(r.path), sas, sp); err != nil {
		return err
	}

	if !a.enforce {
		return nil
	}

	switch a.service {
	case azurestorage.TableService:
		return checkKeys(r, sas.KeyRange())
	case azurestorage.BlobService:
		return a.checkBlob(r, sas, sp)
	case azurestorage.QueueService:
	}

	return nil
}

func (a storageAuthenticator) allows(need sasNeed, table string, sas azurestorage.SAS, sp string) error {
	if sas.Account() {
		return need.allowedByAccount(sas, a.service)
	}

	if need.accountSAS || (a.service == azurestorage.TableService && !strings.EqualFold(sas.Table(), table)) {
		return errNotAuthorized()
	}

	return need.allowedBy(sp)
}

func errNotAuthorized() error {
	return cerrors.New(cerrors.PermissionDenied, "This request is not authorized to perform this operation.")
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
// not parse is no limit here; checkSigned refuses it.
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
	req := addressOf(r, c)

	ctx, err := a.signIn(&req)
	if err != nil {
		return nil, err
	}

	if err := a.checkCopySource(&req, c); err != nil {
		return nil, err
	}

	return ctx, nil
}

func (a storageAuthenticator) signIn(r *storageRequest) (context.Context, error) {
	if _, ok := bearerToken(r.Request); ok {
		return bearerAuthenticator{tokens: a.tokens, audiences: []string{storageAudience}}.Authenticate(r.Request, nil)
	}

	if key, ok := azurestorage.ParseSharedKey(r.Request); ok {
		return a.sharedKey(r, key)
	}

	if r.Header.Get("Authorization") != "" {
		return nil, cerrors.New(cerrors.Unauthenticated, "Request is missing a Bearer authentication token")
	}

	if sas, ok := azurestorage.ParseSAS(r.q); ok {
		return a.sas(r, sas)
	}

	return a.anonymous(r)
}

func (a storageAuthenticator) sharedKey(r *storageRequest, k azurestorage.SharedKey) (context.Context, error) {
	date, err := http.ParseTime(azurestorage.SignedDate(r.Request))
	if err != nil {
		return nil, errStorageAuth("the date header is missing or malformed.")
	}

	if age := a.clock.Now().Sub(date); age > maxClockSkew || age < -maxClockSkew {
		return nil, errStorageAuth("the date header is too far from the server time.")
	}

	if err := a.checkKeyAccess(r); err != nil {
		return nil, err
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

	if err := a.checkKeyAccess(r); err != nil {
		return nil, err
	}

	sas.Resource = azurestorage.CanonicalizedResource(a.service, r.accountName(), a.signedPath(r, sas))

	if !a.anyKey(r, func(key string) bool { return sas.SignedWith(a.service, r.accountName(), key) }) {
		return nil, errStorageAuth("signature did not match.")
	}

	if err := a.checkSigned(r, sas); err != nil {
		return nil, err
	}

	return withStorageCaller(r, r.accountName()), nil
}

// checkSigned checks what only counts in a SAS with a good signature: that its
// window can be read, and the address of the caller.
func (a storageAuthenticator) checkSigned(r *storageRequest, sas azurestorage.SAS) error {
	limits, err := a.limitsOf(r, sas)
	if err != nil {
		return err
	}

	if _, ok := azurestorage.ParseSASTime(limits.Expiry); !ok {
		return errStorageAuth("the SAS expiry time (se) is missing or malformed.")
	}

	if _, ok := azurestorage.ParseSASTime(limits.Start); !ok && limits.Start != "" {
		return errStorageAuth("the SAS start time (st) is malformed.")
	}

	addr, err := netip.ParseAddrPort(r.RemoteAddr)
	if !sas.AllowsIP(addr.Addr()) || (err != nil && sas.LimitsIP()) {
		return cerrors.NewReason(cerrors.PermissionDenied, azurestorage.ReasonAuthorizationSourceIPMismatch,
			"This request is not authorized to perform this operation using this source IP.")
	}

	return nil
}

// checkKeyAccess refuses the account keys, and with them every SAS, when the
// account was set to take Entra tokens only.
func (a storageAuthenticator) checkKeyAccess(r *storageRequest) error {
	if a.accounts == nil {
		return nil
	}

	attrs, err := a.accounts.BucketAttributes(r.Context(), r.accountName())
	if err != nil {
		return err
	}

	if attrs.AllowSharedKeyAccess != nil && !*attrs.AllowSharedKeyAccess {
		return cerrors.NewReason(cerrors.PermissionDenied, azurestorage.ReasonKeyBasedAuthenticationNotPermitted,
			"Key based authentication is not permitted on this storage account.")
	}

	return nil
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

// bearerChallengeVersion is the first x-ms-version that answers a refused
// anonymous read with 401. Older ones answer 404, or 409 when the account
// allows no public access.
const bearerChallengeVersion = "2019-12-12"

// anonymous lets a request without credentials read a public container.
// https://learn.microsoft.com/en-us/rest/api/storageservices/authorize-with-azure-active-directory#responses-to-anonymous-read-requests
func (a storageAuthenticator) anonymous(r *storageRequest) (context.Context, error) {
	noCredentials := cerrors.NewReason(cerrors.Unauthenticated, azurestorage.ReasonNoCredentials,
		"Server failed to authenticate the request. Please refer to the information in the www-authenticate header.")

	// On a bare host a queue or table of an unknown account looks like a blob.
	// Neither is ever public.
	otherService := a.service != azurestorage.BlobService || queue.IsClient(r.Request) || tablestorage.IsClient(r.Request)

	if container, _ := r.container(); otherService || container == "" || !isRead(r.Method) {
		return nil, noCredentials
	}

	err := a.checkPublicRead(r)
	if err != nil && r.Header.Get("X-Ms-Version") >= bearerChallengeVersion {
		return nil, noCredentials
	}

	if err != nil {
		return nil, err
	}

	return authctx.WithCaller(r.Context(), authctx.Caller{Cloud: cloudName, Kind: authctx.KindAnonymous}), nil
}

// checkPublicRead refuses a read that the public access level of the container
// does not open. The access policy and the tags of blobs ask for authorization.
// https://learn.microsoft.com/en-us/rest/api/storageservices/get-blob-tags#authorization
func (a storageAuthenticator) checkPublicRead(r *storageRequest) error {
	level := ""
	closed := slices.Contains([]string{compACL, compTags, compFindBlobs}, r.q.Get("comp"))

	if a.accounts != nil && !closed {
		level, _, _ = a.accounts.ContainerAccessPolicy(r.Context(), r.containerKey())

		attrs, err := a.accounts.BucketAttributes(r.Context(), r.accountName())
		if err != nil {
			return err
		}

		if err := attrs.CheckPublicAccess(level); err != nil {
			return err
		}
	}

	if _, blob := r.container(); level == publicContainer || (level == publicBlob && blob != "") {
		return nil
	}

	return cerrors.NewReason(cerrors.NotFound, azurestorage.ReasonResourceNotFound, "The specified resource does not exist.")
}

// withStorageCaller names the storage account as the caller: a key belongs to
// the account and to no user.
func withStorageCaller(r *storageRequest, account string) context.Context {
	return authctx.WithCaller(r.Context(), authctx.Caller{Cloud: cloudName, Kind: authctx.KindApp, ID: account, Display: account})
}

func errStorageAuth(why string) error {
	return cerrors.New(cerrors.Unauthenticated, "Server failed to authenticate the request: "+why)
}
