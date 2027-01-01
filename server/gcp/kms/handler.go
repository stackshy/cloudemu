// Package kms implements the cloudkms.googleapis.com v1 REST control plane as a
// server.Handler. Real google.golang.org/api/cloudkms/v1 and
// cloud.google.com/go/kms clients, gcloud, and the Terraform google provider
// pointed at this server CRUD key rings, crypto keys, and crypto-key versions
// end-to-end.
//
// Coverage (v1 REST, control plane):
//
//	POST   /v1/projects/{p}/locations/{l}/keyRings?keyRingId={id}                       : Create key ring
//	GET    /v1/projects/{p}/locations/{l}/keyRings/{r}                                  : Get key ring
//	GET    /v1/projects/{p}/locations/{l}/keyRings                                      : List key rings
//	POST   .../keyRings/{r}/cryptoKeys?cryptoKeyId={id}&skipInitialVersionCreation=     : Create crypto key
//	GET    .../keyRings/{r}/cryptoKeys/{k}                                              : Get crypto key
//	GET    .../keyRings/{r}/cryptoKeys                                                  : List crypto keys
//	PATCH  .../keyRings/{r}/cryptoKeys/{k}?updateMask=                                  : Patch crypto key
//	POST   .../cryptoKeys/{k}:updatePrimaryVersion                                      : Update primary version
//	POST   .../cryptoKeys/{k}/cryptoKeyVersions                                         : Create version
//	GET    .../cryptoKeyVersions/{v}                                                    : Get version
//	GET    .../cryptoKeys/{k}/cryptoKeyVersions                                         : List versions
//	PATCH  .../cryptoKeyVersions/{v}?updateMask=                                        : Patch version (state)
//	POST   .../cryptoKeyVersions/{v}:destroy                                            : Schedule destruction
//	POST   .../cryptoKeyVersions/{v}:restore                                            : Restore scheduled version
//	{GET,POST} .../{keyRings/{r}|.../cryptoKeys/{k}}:{get,set}IamPolicy/:testIamPermissions
//
// keyRings.create, cryptoKeys.create and cryptoKeyVersions.create are
// synchronous: they return the resource directly, not a long-running
// operation. On cryptoKeys.create without skipInitialVersionCreation the
// handler auto-creates version 1 in state ENABLED (and sets it primary for
// ENCRYPT_DECRYPT keys), matching real Cloud KMS. Version destruction is a
// state transition to DESTROY_SCHEDULED. The version, key and ring persist.
//
// Data plane:
//
//	POST   .../cryptoKeys/{k}:encrypt and .../cryptoKeyVersions/{v}:encrypt             : AES-GCM encrypt
//	POST   .../cryptoKeys/{k}:decrypt                                                   : AES-GCM decrypt
//	POST   .../cryptoKeyVersions/{v}:asymmetricSign and :asymmetricDecrypt              : RSA, ECDSA, Ed25519
//	GET    .../cryptoKeyVersions/{v}/publicKey                                          : PKIX PEM public key
//	POST   .../cryptoKeyVersions/{v}:macSign and :macVerify                             : HMAC
//	POST   /v1/projects/{p}/locations/{l}:generateRandomBytes                           : Random bytes
//
// Each version gets real key material from the Go stdlib on first data-plane
// use and keeps it, so ciphertexts and signatures stay valid after rotation.
// The symmetric ciphertext carries its version id, so decrypt always picks the
// version that sealed it. Import jobs, EKM/external keys and Autokey are out of
// scope; new versions go straight to ENABLED (no async PENDING_GENERATION).
package kms

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
)

const (
	pathPrefix        = "/v1/projects/"
	keyRingsSeg       = "keyRings"
	cryptoKeysSeg     = "cryptoKeys"
	versionsSeg       = "cryptoKeyVersions"
	projectsSeg       = "projects"
	locationsSeg      = "locations"
	minHeadParts      = 5 // [projects, {p}, locations, {l}, keyRings]
	keyRingsHeadIndex = 4

	verbUpdatePrimary = "updatePrimaryVersion"
	verbDestroy       = "destroy"
	verbRestore       = "restore"
	verbGetIam        = "getIamPolicy"
	verbSetIam        = "setIamPolicy"
	verbTestIam       = "testIamPermissions"
)

// routeKind identifies which Cloud KMS endpoint a path addresses.
type routeKind int

const (
	kindKeyRingColl routeKind = iota
	kindKeyRing
	kindCryptoKeyColl
	kindCryptoKey
	kindVersionColl
	kindVersion
	kindLocation // locations/{l}:generateRandomBytes
)

type route struct {
	project, location           string
	keyRing, cryptoKey, version string
	verb                        string
	kind                        routeKind
}

// Handler serves cloudkms.googleapis.com v1 requests against the Cloud KMS
// driver. Key ring and crypto key IAM policies live in the
// shared GCP resource-policy store.
type Handler struct {
	kms kmsdriver.CloudKMS
	iam gcpiam.Store
}

// New returns a Cloud KMS handler over kms, keeping IAM policies in iam.
func New(kms kmsdriver.CloudKMS, iam gcpiam.Store) *Handler {
	return &Handler{kms: kms, iam: iam}
}

// ref converts the parsed path to the driver's resource reference.
func (rt *route) ref() *kmsdriver.GCPKeyRef {
	return &kmsdriver.GCPKeyRef{
		Project: rt.project, Location: rt.location,
		KeyRing: rt.keyRing, CryptoKey: rt.cryptoKey, Version: rt.version,
	}
}

// Path-tail depths after the [projects, {p}, locations, {l}, keyRings] head:
// the number of segments following the keyRings segment.
const (
	depthKeyRing       = 1 // keyRings/{r}
	depthCryptoKeyColl = 2 // keyRings/{r}/cryptoKeys
	depthCryptoKey     = 3 // keyRings/{r}/cryptoKeys/{k}
	depthVersionColl   = 4 // .../cryptoKeys/{k}/cryptoKeyVersions
	depthVersion       = 5 // .../cryptoKeyVersions/{v}
	depthPublicKey     = 6 // .../cryptoKeyVersions/{v}/publicKey
)

// parseRoute decomposes a Cloud KMS v1 path. The trailing segment may carry a
// ":verb" suffix.
func parseRoute(urlPath string) (*route, bool) {
	// terraform-provider-google's crypto-key delete lists the key's versions via
	// a URL that doubles the version prefix (".../v1/v1/projects/...") when the
	// KMS endpoint is overridden, so a real `terraform destroy` of a crypto key
	// would 404 here. Collapse the redundant leading segment before matching.
	urlPath = strings.Replace(urlPath, "/v1/v1/", "/v1/", 1)

	if !strings.HasPrefix(urlPath, pathPrefix) {
		return nil, false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")
	if len(parts) == minHeadParts-1 && parts[0] == projectsSeg && parts[2] == locationsSeg {
		loc, verb, _ := strings.Cut(parts[3], ":")
		if verb != verbGenerateRandomBytes {
			return nil, false
		}

		return &route{project: parts[1], location: loc, verb: verb, kind: kindLocation}, true
	}

	if len(parts) < minHeadParts || parts[0] != projectsSeg ||
		parts[2] != locationsSeg || parts[keyRingsHeadIndex] != keyRingsSeg {
		return nil, false
	}

	rt := &route{project: parts[1], location: parts[3]}
	if !fillRoute(rt, parts[minHeadParts:]) {
		return nil, false
	}

	return rt, true
}

// fillRoute assigns the resource ids from the path tail after the keyRings
// segment and classifies the endpoint kind.
//
//nolint:gocyclo // flat switch over the six fixed KMS path depths; each arm trivial.
func fillRoute(rt *route, rest []string) bool {
	switch len(rest) {
	case 0:
		rt.kind = kindKeyRingColl
	case depthKeyRing:
		rt.keyRing, rt.verb, _ = strings.Cut(rest[0], ":")
		rt.kind = kindKeyRing
	case depthCryptoKeyColl:
		if rest[1] != cryptoKeysSeg {
			return false
		}

		rt.keyRing, rt.kind = rest[0], kindCryptoKeyColl
	case depthCryptoKey:
		if rest[1] != cryptoKeysSeg {
			return false
		}

		rt.keyRing = rest[0]
		rt.cryptoKey, rt.verb, _ = strings.Cut(rest[2], ":")
		rt.kind = kindCryptoKey
	case depthVersionColl:
		if rest[1] != cryptoKeysSeg || rest[3] != versionsSeg {
			return false
		}

		rt.keyRing, rt.cryptoKey, rt.kind = rest[0], rest[2], kindVersionColl
	case depthVersion:
		if rest[1] != cryptoKeysSeg || rest[3] != versionsSeg {
			return false
		}

		rt.keyRing, rt.cryptoKey = rest[0], rest[2]
		rt.version, rt.verb, _ = strings.Cut(rest[4], ":")
		rt.kind = kindVersion
	case depthPublicKey:
		if rest[1] != cryptoKeysSeg || rest[3] != versionsSeg || rest[5] != verbPublicKey {
			return false
		}

		rt.keyRing, rt.cryptoKey, rt.version = rest[0], rest[2], rest[4]
		rt.verb, rt.kind = verbPublicKey, kindVersion
	default:
		return false
	}

	return true
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "cloudkms"

// claims accepts /v1/projects/{p}/locations/{l}/keyRings[...] paths. Its
// keyRings resource-type guard is disjoint from every other /v1/projects/
// handler (memorystore's instances, GKE's clusters, cloudfunctions' functions,
// eventarc's triggers, scheduler's jobs, vertexai, artifactregistry's
// repositories), but it must precede Firestore's permissive /v1/projects/
// prefix.
func (*Handler) claims(r *http.Request) bool {
	rt, ok := parseRoute(r.URL.Path)
	return ok && rt.project != "" && rt.location != ""
}

// Routes declares the key rings, also under the doubled version the Terraform
// provider sends, and the verbs on a location.
func (h *Handler) Routes() []server.Route {
	autokey := sharedpath.Routes(serviceLabel, claimsAutokey,
		"/v1/projects/{project}/"+autokeySeg, "/v1/folders/{folder}/"+autokeySeg,
		// The verb is part of the last segment, so the template cannot name it.
		"/v1/folders/{folder}",
	)
	autokey = append(autokey, sharedpath.ProjectVerbs().Choose(serviceLabel, claimsAutokey))

	return server.WithCodec(gcprest.OnePlatform, append(append(autokey, sharedpath.Routes(serviceLabel, h.claims,
		pathPrefix+"{project}/locations/{location}/"+keyRingsSeg+"/**",
		"/v1"+pathPrefix+"{project}/locations/{location}/"+keyRingsSeg+"/**",
		"/v1"+pathPrefix+"{project}/locations/{location}",
	)...),
		sharedpath.Locations().Choose(serviceLabel, h.claims),
	))
}

// ServeHTTP routes on the parsed endpoint kind.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if parent, effective, ok := autokeyParent(r.URL.Path); ok {
		h.serveAutokey(w, r, parent, effective)
		return
	}

	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Cloud KMS path"))
		return
	}

	switch rt.kind {
	case kindKeyRingColl:
		h.serveKeyRingCollection(w, r, rt)
	case kindKeyRing:
		h.serveKeyRing(w, r, rt)
	case kindCryptoKeyColl:
		h.serveCryptoKeyCollection(w, r, rt)
	case kindCryptoKey:
		h.serveCryptoKey(w, r, rt)
	case kindVersionColl:
		h.serveVersionCollection(w, r, rt)
	case kindVersion:
		h.serveVersion(w, r, rt)
	case kindLocation:
		postOnly(w, r, func() { h.generateRandomBytes(w, r) })
	}
}

func (h *Handler) serveKeyRingCollection(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodPost:
		h.createKeyRing(w, r, rt)
	case http.MethodGet:
		h.listKeyRings(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) serveKeyRing(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.verb != "" {
		h.serveIamVerb(w, r, rt)
		return
	}

	if r.Method == http.MethodGet {
		h.getKeyRing(w, r, rt)
		return
	}

	writeUnsupported(w)
}

func (h *Handler) serveCryptoKeyCollection(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodPost:
		h.createCryptoKey(w, r, rt)
	case http.MethodGet:
		h.listCryptoKeys(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) serveCryptoKey(w http.ResponseWriter, r *http.Request, rt *route) {
	switch rt.verb {
	case "":
		h.serveCryptoKeyNoVerb(w, r, rt)
	case verbUpdatePrimary:
		postOnly(w, r, func() { h.updatePrimaryVersion(w, r, rt) })
	case verbEncrypt:
		postOnly(w, r, func() { h.encrypt(w, r, rt) })
	case verbDecrypt:
		postOnly(w, r, func() { h.decrypt(w, r, rt) })
	default:
		h.serveIamVerb(w, r, rt)
	}
}

func (h *Handler) serveCryptoKeyNoVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodGet:
		h.getCryptoKey(w, r, rt)
	case http.MethodPatch:
		h.patchCryptoKey(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) serveVersionCollection(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodPost:
		h.createVersion(w, r, rt)
	case http.MethodGet:
		h.listVersions(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) serveVersion(w http.ResponseWriter, r *http.Request, rt *route) {
	switch rt.verb {
	case "":
		h.serveVersionNoVerb(w, r, rt)
	case verbDestroy:
		postOnly(w, r, func() { h.destroyVersion(w, r, rt) })
	case verbRestore:
		postOnly(w, r, func() { h.restoreVersion(w, r, rt) })
	default:
		h.serveVersionDataPlane(w, r, rt)
	}
}

// serveVersionDataPlane dispatches the cryptographic custom methods that
// address a specific CryptoKeyVersion.
func (h *Handler) serveVersionDataPlane(w http.ResponseWriter, r *http.Request, rt *route) {
	switch rt.verb {
	case verbEncrypt:
		postOnly(w, r, func() { h.encrypt(w, r, rt) })
	case verbAsymmetricSign:
		postOnly(w, r, func() { h.asymmetricSign(w, r, rt) })
	case verbAsymmetricDecrypt:
		postOnly(w, r, func() { h.asymmetricDecrypt(w, r, rt) })
	case verbMacSign, verbMacVerify:
		postOnly(w, r, func() { h.macOp(w, r, rt) })
	case verbPublicKey:
		getOnly(w, r, func() { h.getPublicKey(w, r, rt) })
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) serveVersionNoVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodGet:
		h.getVersion(w, r, rt)
	case http.MethodPatch:
		h.patchVersion(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

// serveIamVerb serves the IAM policy custom methods shared by keyRings and
// cryptoKeys once the addressed resource is known to exist.
func (h *Handler) serveIamVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.verb != verbGetIam && rt.verb != verbSetIam && rt.verb != verbTestIam {
		writeUnsupported(w)
		return
	}

	ref := rt.ref()
	name := ref.RingName()
	_, err := h.kms.GetKeyRing(r.Context(), ref)

	if rt.kind == kindCryptoKey {
		name = ref.KeyName()
		_, err = h.kms.GetCryptoKey(r.Context(), ref)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcpiam.Serve(w, r, rt.verb, name, h.iam)
}

func writeUnsupported(w http.ResponseWriter) {
	gcprest.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, gcprest.ReasonBadRequest, "unsupported Cloud KMS operation"))
}

func getOnly(w http.ResponseWriter, r *http.Request, fn func()) {
	if r.Method == http.MethodGet {
		fn()
		return
	}

	writeUnsupported(w)
}

func postOnly(w http.ResponseWriter, r *http.Request, fn func()) {
	if r.Method == http.MethodPost {
		fn()
		return
	}

	writeUnsupported(w)
}
