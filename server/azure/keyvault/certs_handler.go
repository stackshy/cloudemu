// This file implements the Azure Key Vault certificates data-plane API
// (/certificates/…, /deletedcertificates/…) as a server.Handler. It claims the
// certificate routes on the vault host so certificate requests reach Key Vault
// instead of falling through to the permissive Table/Blob storage fallbacks
// (which mis-parse them into an odata "PartitionKey and RowKey are required"
// error). Real azcertificates clients, and raw REST callers, create
// self-signed certificates and get, list, delete and recover them against the
// KeyVaultCertificates surface of the secrets driver.
//
// Coverage (Key Vault 7.x REST shapes):
//
//	POST   /certificates/{name}/create           : create (self-signed) certificate
//	POST   /certificates/{name}/import           : import a PKCS#12 or PEM certificate
//	PATCH  /certificates/{name}[/{version}]       : update attributes, tags and policy
//	PATCH  /certificates/{name}/policy            : update certificate policy
//	POST   /certificates/{name}/backup            : back up certificate (all versions, key and secret)
//	POST   /certificates/restore                  : restore certificate from a backup
//	GET    /certificates/{name}[/{version}]       : get current or specific version
//	GET    /certificates/{name}/versions          : list versions
//	GET    /certificates/{name}/policy            : get certificate policy
//	GET    /certificates/{name}/pending           : get (completed) create operation
//	PATCH  /certificates/{name}/pending           : request cancellation (the operation is already complete)
//	GET    /certificates                          : list certificates
//	PUT    /certificates/issuers/{name}           : set issuer (also GET, PATCH, DELETE); GET /certificates/issuers lists
//	PUT    /certificates/contacts                 : set contacts (also GET, DELETE)
//	DELETE /certificates/{name}                   : soft-delete certificate
//	GET    /deletedcertificates                   : list deleted certificates
//	GET    /deletedcertificates/{name}            : get deleted certificate
//	POST   /deletedcertificates/{name}/recover    : recover deleted certificate
//	DELETE /deletedcertificates/{name}            : purge deleted certificate
package keyvault

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

const (
	certsPrefix        = "/certificates"
	deletedCertsPrefix = "/deletedcertificates"
	pendingSeg         = "pending"
	policySeg          = "policy"
	importSeg          = "import"
)

// CertsHandler serves the Key Vault certificates data-plane API against a
// backend that implements the Azure-specific KeyVaultCertificates surface.
type CertsHandler struct {
	kv  secretsdriver.KeyVaultCertificates
	cfg secretsdriver.KeyVaultCertificateConfig
}

// NewCerts returns a certificates handler backed by s. s must implement the
// Azure-specific KeyVaultCertificates surface (the Azure provider mock does); a
// backend that does not is served 500 on every certificates data-plane call.
func NewCerts(s secretsdriver.Secrets) *CertsHandler {
	kv, _ := s.(secretsdriver.KeyVaultCertificates)
	cfg, _ := s.(secretsdriver.KeyVaultCertificateConfig)

	return &CertsHandler{kv: kv, cfg: cfg}
}

// claims accepts /certificates and /deletedcertificates data-plane requests.
// This is the routing fix: without it these paths fall through to the
// permissive storage fallbacks. Disjoint from ARM (/subscriptions/…) and from
// the secrets (/secrets) and keys (/keys) surfaces.
func (*CertsHandler) claims(r *http.Request) bool {
	_, p, ok := vaultScope(r)
	if !ok {
		return false
	}

	return p == certsPrefix || strings.HasPrefix(p, certsPrefix+"/") ||
		p == deletedCertsPrefix || strings.HasPrefix(p, deletedCertsPrefix+"/")
}

// Routes declares the certificate collections on a vault host and, on the bare host, under
// the vault name.
func (h *CertsHandler) Routes() []server.Route {
	return server.WithCodec(azurearm.DataPlane(errorTable("CertificateNotFound")), vaultRoutes(h.claims, certsPrefix, deletedCertsPrefix))
}

// ServeHTTP answers the bearer challenge for unauthenticated requests, then
// routes on the vault-stripped path and method.
func (h *CertsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, kvPath, _ := vaultScope(r)

	serveDataPlane(w, r, kvPath, h.kv == nil, "Key Vault certificates backend unavailable", dataPlaneRoutes{
		softDeleted:   softDeletedFunc(h.kv),
		deletedPrefix: deletedCertsPrefix,
		mainPrefix:    certsPrefix,
		routeDeleted:  func(tail string) { h.routeDeleted(w, r, tail) },
		routeMain:     func(tail string) { h.routeCerts(w, r, tail) },
	})
}

func (h *CertsHandler) routeCerts(w http.ResponseWriter, r *http.Request, tail string) {
	// issuers and contacts are vault-level configuration, not certificate names.
	switch {
	case tail == issuersSeg:
		h.routeIssuers(w, r, "")
		return
	case strings.HasPrefix(tail, issuersSeg+"/") && !strings.Contains(tail[len(issuersSeg)+1:], "/"):
		h.routeIssuers(w, r, tail[len(issuersSeg)+1:])
		return
	case tail == contactsSeg:
		h.routeContacts(w, r)
		return
	}

	if tail == restoreSeg && r.Method == http.MethodPost {
		h.restoreCertificate(w, r)
		return
	}

	if tail == "" {
		if r.Method == http.MethodGet {
			h.listCertificates(w, r)
			return
		}

		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")

		return
	}

	name, sub, hasSub := strings.Cut(tail, "/")
	if !hasSub {
		h.routeBareCert(w, r, name)
		return
	}

	h.routeNamedCert(w, r, name, sub)
}

// routeBareCert dispatches /certificates/{name} requests by method.
func (h *CertsHandler) routeBareCert(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		h.getCertificate(w, r, name, "")
	case http.MethodDelete:
		h.deleteCertificate(w, r, name)
	case http.MethodPatch:
		h.updateCertificate(w, r, name, "")
	default:
		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")
	}
}

// routeNamedCert dispatches /certificates/{name}/{sub} requests. sub is a
// reserved segment (create/import/backup/versions/policy/pending) or a
// certificate version.
func (h *CertsHandler) routeNamedCert(w http.ResponseWriter, r *http.Request, name, sub string) {
	if h.routeReservedCertSub(w, r, name, sub) {
		return
	}

	switch {
	case strings.Contains(sub, "/"):
		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")
	case r.Method == http.MethodGet:
		h.getCertificate(w, r, name, sub)
	case r.Method == http.MethodPatch:
		h.updateCertificate(w, r, name, sub)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")
	}
}

// routeReservedCertSub handles the reserved sub-segments of
// /certificates/{name}, returning true when it served the request.
func (h *CertsHandler) routeReservedCertSub(w http.ResponseWriter, r *http.Request, name, sub string) bool {
	if r.Method == http.MethodPost {
		return h.routeCertAction(w, r, name, sub)
	}

	switch {
	case sub == versionsSeg && r.Method == http.MethodGet:
		h.listCertificateVersions(w, r, name)
	case sub == policySeg && r.Method == http.MethodGet:
		h.getCertificatePolicy(w, r, name)
	case sub == policySeg && r.Method == http.MethodPatch:
		h.updateCertificatePolicy(w, r, name)
	case sub == pendingSeg && r.Method == http.MethodGet:
		h.getCertificateOperation(w, r, name)
	case sub == pendingSeg && r.Method == http.MethodPatch:
		h.updateCertificateOperation(w, r, name)
	default:
		return false
	}

	return true
}

// routeCertAction handles POST /certificates/{name}/{create|import|backup}.
func (h *CertsHandler) routeCertAction(w http.ResponseWriter, r *http.Request, name, sub string) bool {
	switch sub {
	case createSeg:
		h.createCertificate(w, r, name)
	case importSeg:
		h.importCertificate(w, r, name)
	case backupSeg:
		h.backupCertificate(w, r, name)
	default:
		return false
	}

	return true
}

// routeDeleted dispatches /deletedcertificates[...] requests. It mirrors the
// secrets and keys soft-delete routers (get/purge/recover).
//
//nolint:dupl // parallel soft-delete router for certificates vs secrets/keys; the shared shape is intentional
func (h *CertsHandler) routeDeleted(w http.ResponseWriter, r *http.Request, tail string) {
	if tail == "" {
		if r.Method == http.MethodGet {
			h.listDeletedCertificates(w, r)
			return
		}

		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")

		return
	}

	name, sub, hasSub := strings.Cut(tail, "/")

	switch {
	case !hasSub && r.Method == http.MethodGet:
		h.getDeletedCertificate(w, r, name)
	case !hasSub && r.Method == http.MethodDelete:
		h.purgeDeletedCertificate(w, r, name)
	case sub == recoverSeg && r.Method == http.MethodPost:
		h.recoverDeletedCertificate(w, r, name)
	default:
		writeErr(w, http.StatusMethodNotAllowed, "BadRequest", "unsupported Key Vault operation")
	}
}
