// Package keyvault implements the Azure Key Vault secrets data-plane API
// (/secrets/…, /deletedsecrets/…) as a server.Handler. Real
// github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets clients
// pointed at this server set, read, update, list, delete, recover, back up and
// restore secrets against the shared secrets driver.
//
// Key Vault uses challenge-based auth: the SDK's first request carries no
// Authorization header and expects a 401 with a WWW-Authenticate challenge
// before retrying with a bearer token. The handler serves that challenge and
// accepts any token. Point clients at the server with
// DisableChallengeResourceVerification since the emulated vault's host is not
// under vault.azure.net.
//
// Coverage (Key Vault 7.x REST shapes):
//
//	PUT    /secrets/{name}               : set secret (create or new version)
//	GET    /secrets/{name}[/{version}]   : get current or specific version
//	PATCH  /secrets/{name}/{version}     : update version attributes/tags
//	GET    /secrets/{name}/versions      : list versions
//	GET    /secrets                      : list secrets
//	DELETE /secrets/{name}               : soft-delete secret
//	POST   /secrets/{name}/backup        : backup secret
//	POST   /secrets/restore              : restore secret
//	GET    /deletedsecrets               : list deleted secrets
//	GET    /deletedsecrets/{name}        : get deleted secret
//	POST   /deletedsecrets/{name}/recover: recover deleted secret
//	DELETE /deletedsecrets/{name}        : purge deleted secret
package keyvault

import (
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/scope"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const (
	pathPrefix    = "/secrets"
	deletedPrefix = "/deletedsecrets"
	versionsSeg   = "versions"
	backupSeg     = "backup"
	restoreSeg    = "restore"
	recoverSeg    = "recover"
)

// Handler serves the Key Vault secrets data-plane API against a Secrets driver
// that also implements the Azure-specific KeyVaultSecrets surface.
type Handler struct {
	kv secretsdriver.KeyVaultSecrets
}

// New returns a Key Vault handler backed by s. s must implement the
// Azure-specific KeyVaultSecrets surface (the Azure provider mock does); a
// backend that does not is served 500 on every data-plane call.
func New(s secretsdriver.Secrets) *Handler {
	kv, _ := s.(secretsdriver.KeyVaultSecrets)

	return &Handler{kv: kv}
}

// Routes declares the secret collections on a vault host and, on the bare host, under
// the vault name.
func (*Handler) Routes() []server.Route {
	return server.WithCodec(azurearm.DataPlane(errorTable("SecretNotFound")), vaultRoutes(pathPrefix, deletedPrefix))
}

// vaultRoutes declares the data-plane collections under prefixes. The REST
// reference marks api-version as required on each of them.
func vaultRoutes(prefixes ...string) []server.Route {
	routes := make([]server.Route, 0, 2*len(prefixes)) //nolint:mnd // a host route and a path route per prefix

	for _, p := range prefixes {
		routes = append(routes,
			server.Route{
				Service: vaultProviderName, DataPlane: scope.DataPlaneKeyVault, APIVersion: server.APIVersionPresent,
				Match: server.Match{Hosts: vaultHosts(), Template: p + "/**"},
			},
			server.Route{
				Service: vaultProviderName, DataPlane: scope.DataPlaneKeyVault, APIVersion: server.APIVersionPresent,
				Match: server.Match{Template: "/{vault}" + p + "/**"}, Owns: ownsVaultPath,
			},
		)
	}

	return routes
}

// vaultHosts are the router host patterns of the vault endpoints.
func vaultHosts() []string {
	hosts := make([]string, len(vaultSuffixes))
	for i, s := range vaultSuffixes {
		hosts[i] = "*" + s
	}

	return hosts
}

// ServeHTTP answers the bearer challenge for unauthenticated requests, then
// routes on the vault-stripped path and method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, kvPath := vaultScope(r)

	serveDataPlane(w, r, kvPath, h.kv == nil, "Key Vault secrets backend unavailable", dataPlaneRoutes{
		deletedPrefix: deletedPrefix,
		mainPrefix:    pathPrefix,
		softDeleted:   softDeletedFunc(h.kv),
		routeDeleted:  func(tail string) { h.routeDeleted(w, r, tail) },
		routeMain:     func(tail string) { h.routeSecrets(w, r, tail) },
	})
}

// dataPlaneRoutes describes how a Key Vault data-plane handler splits its two
// path spaces (the live surface and its /deleted… counterpart).
type dataPlaneRoutes struct {
	deletedPrefix string
	mainPrefix    string
	routeDeleted  func(tail string)
	routeMain     func(tail string)
	// softDeleted, when set, reports whether a vault name is soft-deleted.
	softDeleted func(vault string) bool
}

// softDeletedFunc returns the soft-delete check of a backend that models
// deleted vaults, or nil.
func softDeletedFunc(kv any) func(string) bool {
	if c, ok := kv.(interface{ IsVaultSoftDeleted(string) bool }); ok {
		return c.IsVaultSoftDeleted
	}

	return nil
}

// serveDataPlane runs the shared Key Vault data-plane preamble: bearer
// challenge, backend-availability check, then dispatch to the deleted or main
// path space. Used by both the secrets and keys handlers.
// path is the vault-stripped Key Vault data-plane path (from vaultScope), so a
// bare-host /{vault}/secrets/… routes identically to a vault-host /secrets/….
func serveDataPlane(
	w http.ResponseWriter, r *http.Request, path string, backendUnavailable bool, unavailableMsg string, routes dataPlaneRoutes,
) {
	if bearerChallenge(w, r) {
		return
	}

	if backendUnavailable {
		writeCErr(w, cerrors.New(cerrors.Internal, unavailableMsg))
		return
	}

	// A soft-deleted vault has no data plane: on real Azure its DNS name stops
	// resolving. The closest HTTP answer is a 404 VaultNotFound.
	if routes.softDeleted != nil && routes.softDeleted(vaultFromRequest(r)) {
		writeCErr(w, cerrors.NewReason(cerrors.NotFound, codeVaultNotFound, "The vault '"+vaultFromRequest(r)+"' is deleted."))
		return
	}

	if path == routes.deletedPrefix || strings.HasPrefix(path, routes.deletedPrefix+"/") {
		routes.routeDeleted(strings.Trim(strings.TrimPrefix(path, routes.deletedPrefix), "/"))
		return
	}

	routes.routeMain(strings.Trim(strings.TrimPrefix(path, routes.mainPrefix), "/"))
}

// routeSecrets dispatches /secrets[...] requests.
func (h *Handler) routeSecrets(w http.ResponseWriter, r *http.Request, tail string) {
	switch {
	case tail == "" && r.Method == http.MethodGet:
		h.listSecrets(w, r)
	case tail == restoreSeg && r.Method == http.MethodPost:
		h.restoreSecret(w, r)
	case tail == "":
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported Key Vault operation"))
	default:
		h.routeNamedSecret(w, r, tail)
	}
}

// routeNamedSecret dispatches /secrets/{name}[/{version}|/versions|/backup].
func (h *Handler) routeNamedSecret(w http.ResponseWriter, r *http.Request, tail string) {
	name, sub, hasSub := strings.Cut(tail, "/")
	if !hasSub {
		h.routeBareSecret(w, r, name)
		return
	}

	switch {
	case sub == versionsSeg && r.Method == http.MethodGet:
		h.listSecretVersions(w, r, name)
	case sub == backupSeg && r.Method == http.MethodPost:
		h.backupSecret(w, r, name)
	case strings.Contains(sub, "/"):
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported Key Vault operation"))
	case r.Method == http.MethodGet:
		h.getSecret(w, r, name, sub)
	case r.Method == http.MethodPatch:
		h.updateSecret(w, r, name, sub)
	default:
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported Key Vault operation"))
	}
}

// routeBareSecret dispatches /secrets/{name} requests by method.
func (h *Handler) routeBareSecret(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodPut:
		h.setSecret(w, r, name)
	case http.MethodGet:
		h.getSecret(w, r, name, "")
	case http.MethodDelete:
		h.deleteSecret(w, r, name)
	case http.MethodPatch:
		// UpdateSecret with an empty version targets the current version.
		h.updateSecret(w, r, name, "")
	default:
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported Key Vault operation"))
	}
}

// routeDeleted dispatches /deletedsecrets[...] requests.
//
//nolint:dupl // parallel soft-delete router for secrets vs keys; the shared shape is intentional
func (h *Handler) routeDeleted(w http.ResponseWriter, r *http.Request, tail string) {
	if tail == "" {
		if r.Method == http.MethodGet {
			h.listDeletedSecrets(w, r)
			return
		}

		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported Key Vault operation"))

		return
	}

	name, sub, hasSub := strings.Cut(tail, "/")

	switch {
	case !hasSub && r.Method == http.MethodGet:
		h.getDeletedSecret(w, r, name)
	case !hasSub && r.Method == http.MethodDelete:
		h.purgeDeletedSecret(w, r, name)
	case sub == recoverSeg && r.Method == http.MethodPost:
		h.recoverDeletedSecret(w, r, name)
	default:
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported Key Vault operation"))
	}
}

// vaultSuffixes are the DNS suffixes real Key Vault and Managed HSM data-plane
// hosts are addressed under, across Azure public/US Gov/China clouds. The
// vault (or HSM) name is the leading label of the host.
//
//nolint:gochecknoglobals // read-only lookup table, not mutable state
var vaultSuffixes = []string{
	".vault.azure.net",
	".vault.azure.cn",
	".vault.usgovcloudapi.net",
	".managedhsm.azure.net",
	".managedhsm.azure.cn",
	".managedhsm.usgovcloudapi.net",
}

// HostSuffixes returns the DNS suffixes of the vault endpoints in every cloud,
// each with its leading dot.
func HostSuffixes() []string { return slices.Clone(vaultSuffixes) }

// kvDataPlaneKeywords are the leading path segments of the Key Vault data-plane
// surface.
//
//nolint:gochecknoglobals // read-only lookup set, not mutable state
var kvDataPlaneKeywords = map[string]bool{
	"secrets": true, "deletedsecrets": true,
	"keys": true, "deletedkeys": true,
	"certificates": true, "deletedcertificates": true,
}

// vaultScope returns the vault r addresses and the data-plane path without it.
// A {vault}.vault.azure.net host names the vault and leaves the path whole. On
// a bare host, such as localhost:4568, the vault is the first path segment:
// /{vault}/secrets/….
func vaultScope(r *http.Request) (vault, kvPath string) {
	if req, _ := scope.FromContext(r.Context()); req.DataPlane.Key != "" {
		return req.DataPlane.Key, r.URL.Path
	}

	vault, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")

	return vault, "/" + rest
}

// ownsVaultPath reports whether r is a /{vault}/{collection} request on a host
// that names no service. A bare /{collection} is not one: it is how a blob
// container called "secrets", "keys" or "certificates" is addressed. On the
// host of another service, such as {account}.blob.core.windows.net, a path like
// /data/keys/app.pem belongs to that service.
func ownsVaultPath(r *http.Request) bool {
	seg := firstSegment(r.URL.Path)

	return seg != "" && seg != "subscriptions" && !kvDataPlaneKeywords[seg] && !azurearm.IsServiceHost(r.Host)
}

// firstSegment returns the first '/'-separated segment of path.
func firstSegment(path string) string {
	seg, _, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")

	return seg
}

// vaultFromRequest returns the vault name that scopes secret/key/certificate
// isolation for r, so a secret created in one vault is never visible through
// another.
func vaultFromRequest(r *http.Request) string {
	vault, _ := vaultScope(r)

	return vault
}

// bearerChallenge answers an unauthenticated request with the Key Vault bearer
// challenge and reports whether it handled the request. Key Vault SDKs expect a
// 401 with a WWW-Authenticate header before retrying with a token.
func bearerChallenge(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "" {
		return false
	}

	w.Header().Set("WWW-Authenticate",
		`Bearer authorization="https://login.microsoftonline.com/common", resource="https://vault.azure.net"`)
	writeCErr(w, cerrors.New(cerrors.Unauthenticated, "bearer token required"))

	return true
}
