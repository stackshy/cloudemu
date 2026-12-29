// Package objectstorage implements OCI's Object Storage REST API against a
// CloudEmu storage driver. Real github.com/oracle/oci-go-sdk objectstorage
// clients hit this handler the same way they hit
// objectstorage.<region>.oraclecloud.com.
//
// Object Storage carries no API-version prefix; every path is rooted at the
// tenancy namespace, so its routes claim /n and the pre-authenticated request
// redemption prefix and nothing else:
//
//	GET                  /n                                        — get namespace
//	GET                  /n/{ns}                                   — namespace metadata
//	POST/GET             /n/{ns}/b                                 — create, list (by compartmentId)
//	GET/POST/DELETE/HEAD /n/{ns}/b/{bucket}                        — get, update, delete, head
//	GET                  /n/{ns}/b/{bucket}/o                      — list objects
//	PUT/GET/HEAD/DELETE  /n/{ns}/b/{bucket}/o/{object}             — put, get, head, delete
//	GET                  /n/{ns}/b/{bucket}/objectversions         — list object versions
//	POST                 /n/{ns}/b/{bucket}/actions/renameObject
//	POST                 /n/{ns}/b/{bucket}/actions/copyObject     — async, work request
//	POST                 /n/{ns}/b/{bucket}/actions/updateObjectStorageTier
//	POST/GET             /n/{ns}/b/{bucket}/u                      — multipart create, list
//	PUT/POST/GET/DELETE  /n/{ns}/b/{bucket}/u/{object}             — upload, commit, list parts, abort
//	POST/GET             /n/{ns}/b/{bucket}/p                      — pre-authenticated requests
//	GET/DELETE           /n/{ns}/b/{bucket}/p/{parId}
//	POST/GET             /n/{ns}/b/{bucket}/retentionRules
//	PUT/GET/DELETE       /n/{ns}/b/{bucket}/retentionRules/{id}
//	PUT/GET/DELETE       /n/{ns}/b/{bucket}/l                      — object lifecycle policy
//	GET/PUT              /p/{par}/n/{ns}/b/{bucket}/o/{object}     — redeem a PAR
//	GET                  /p/{par}/n/{ns}/b/{bucket}/o/             — list through a ListObjects PAR
//
// Only ListBuckets requires compartmentId: it is the one collection OCI scopes
// by compartment. Every other list here is scoped by the bucket, which already
// belongs to a compartment, so requiring the parameter would reject calls real
// OCI accepts.
//
// Not emulated: /actions/reencrypt[/{object}] and /actions/restoreObjects,
// which need per-object key material and an archive-retrieval lifecycle the
// storage driver has no shape for, plus replication, batchDeleteObjects,
// makeBucketWritable, UpdateNamespaceMetadata and private endpoints. The
// handler claims them so a caller is told why rather than left with a bare 404.
package objectstorage

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// Path segments this handler claims.
const (
	segNamespace        = "n"
	segPAR              = "p"
	segBuckets          = "b"
	segPrivateEndpoints = "pe"

	subObjects        = "o"
	subUploads        = "u"
	subPARs           = "p"
	subActions        = "actions"
	subRetentionRules = "retentionRules"
	subObjectVersions = "objectversions"
	subLifecycle      = "l"

	subReplicationPolicies = "replicationPolicies"
	subReplicationSources  = "replicationSources"
)

// Actions on a bucket.
const (
	actionRename         = "renameObject"
	actionCopy           = "copyObject"
	actionUpdateTier     = "updateObjectStorageTier"
	actionReencrypt      = "reencrypt"
	actionRestoreObjects = "restoreObjects"
	actionBatchDelete    = "batchDeleteObjects"
	actionMakeWritable   = "makeBucketWritable"
)

// Error codes the handler raises itself.
const (
	codeIfMatchFailed = "IfMatchFailed"
)

// Extras is everything OCI Object Storage does that the portable storage driver
// cannot express: the optional OCI capabilities of the storage driver.
// providers/oci/objectstorage implements them; a driver that does not is served
// 501 for every path this handler claims.
type Extras interface {
	driver.OCINamespaceChecker
	driver.OCIPartUploader
	driver.OCIBuckets
	driver.OCIBucketLifecycle
	driver.OCIObjects
	driver.OCIRetentionRules
	driver.OCIPreauthenticatedRequests
}

// Handler serves OCI Object Storage against a storage driver.
type Handler struct {
	store     driver.Bucket
	extras    Extras
	versioned driver.VersionedBucket
}

// New returns an Object Storage handler. work records the asynchronous copy;
// a nil store leaves that path unserved.
func New(b driver.Bucket) *Handler {
	extras, _ := b.(Extras)
	versioned, _ := b.(driver.VersionedBucket)

	return &Handler{store: b, extras: extras, versioned: versioned}
}

// route is a parsed Object Storage path.
type route struct {
	// PARToken is the redemption token of a /p/{token}/… request.
	PARToken  string
	Namespace string
	Bucket    string
	// Sub is the collection under a bucket: o, u, p, actions, retentionRules,
	// objectversions or l.
	Sub string
	// Rest is everything after Sub: an object name (which may contain slashes),
	// a PAR OCID, a retention rule OCID or an action name.
	Rest string
	// HasBucketSeg records whether a /b segment was present. It is what
	// separates /n/{ns}/b from /n/{ns}; sniffing the raw path for "/b" instead
	// misreads a namespace that itself starts with b.
	HasBucketSeg bool
}

// Routes declares the namespace root, each namespace with its buckets and
// private endpoints, and the same under a /p/{token} PAR redemption.
func (*Handler) Routes() []server.Route {
	roots := []string{"", "/" + segPAR + "/{token}"}

	routes := make([]server.Route, 0, 1+3*len(roots))
	routes = append(routes, server.Route{Service: routeService, Match: server.Match{Template: "/" + segNamespace}})

	for _, root := range roots {
		ns := root + "/" + segNamespace + "/{namespace}"
		routes = append(routes,
			server.Route{Service: routeService, Match: server.Match{Template: ns}},
			server.Route{Service: routeService, Match: server.Match{Template: ns + "/" + segBuckets + "/**"}},
			server.Route{Service: routeService, Match: server.Match{Template: ns + "/" + segPrivateEndpoints + "/**"}},
		)
	}

	return server.WithCodec(ocirest.OCI, routes)
}

// routeService is the OCI service the Object Storage routes belong to.
const routeService = "objectstorage"

// parsePath splits an Object Storage path. It accepts the namespace root and
// everything under it, plus a /p/{token}/n/… PAR redemption.
func parsePath(p string) (route, bool) {
	var rt route

	rest := p

	if strings.HasPrefix(rest, "/"+segPAR+"/") {
		rem := rest[len("/"+segPAR+"/"):]

		idx := strings.Index(rem, "/"+segNamespace+"/")
		if idx <= 0 {
			return rt, false
		}

		rt.PARToken = rem[:idx]
		rest = rem[idx:]
	}

	if rest == "/"+segNamespace || rest == "/"+segNamespace+"/" {
		return rt, true
	}

	if !strings.HasPrefix(rest, "/"+segNamespace+"/") {
		return rt, false
	}

	return parseNamespaced(rt, rest[len("/"+segNamespace+"/"):])
}

// parseNamespaced parses everything after /n/: the namespace, then the bucket
// collection under it.
//
//nolint:gocritic // route is built up and returned by value; the caller owns it.
func parseNamespaced(rt route, rem string) (route, bool) {
	rt.Namespace, rem, _ = strings.Cut(rem, "/")
	if rem == "" {
		return rt, true
	}

	var seg string

	seg, rem, _ = strings.Cut(rem, "/")
	if seg == segPrivateEndpoints {
		rt.Sub = segPrivateEndpoints
		return rt, true
	}

	if seg != segBuckets {
		return route{}, false
	}

	rt.HasBucketSeg = true

	if rem == "" {
		return rt, true
	}

	rt.Bucket, rem, _ = strings.Cut(rem, "/")
	if rem == "" {
		return rt, true
	}

	rt.Sub, rt.Rest, _ = strings.Cut(rem, "/")

	return rt, true
}

// ServeHTTP routes on the path shape, then on method.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt, ok := parsePath(r.URL.Path)
	if !ok {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.InvalidArgument, "malformed Object Storage path"))
		return
	}

	if h.extras == nil {
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.Unimplemented,
			"the wired storage driver does not implement OCI namespaces and compartments"))

		return
	}

	if rt.PARToken != "" {
		h.servePAR(w, r, &rt)
		return
	}

	if rt.Namespace == "" {
		h.getNamespace(w, r)
		return
	}

	if !h.namespaceOK(w, r, rt.Namespace) {
		return
	}

	if rt.Bucket == "" {
		h.serveBucketCollection(w, r, &rt)
		return
	}

	if !h.publicReadOK(w, r, &rt) {
		return
	}

	h.serveBucket(w, r, &rt)
}

// namespaceOK rejects a namespace that is not this tenancy's. Real OCI reports
// the same 404 it reports for a missing bucket.
func (h *Handler) namespaceOK(w http.ResponseWriter, r *http.Request, namespace string) bool {
	if err := h.extras.CheckNamespace(r.Context(), namespace); err != nil {
		ocirest.WriteDriverError(w, r, err)
		return false
	}

	return true
}

// serveBucketCollection serves /n/{ns} and /n/{ns}/b.
func (h *Handler) serveBucketCollection(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.Sub == segPrivateEndpoints {
		notEmulated(w, r, "private endpoints are not emulated; every bucket is reached on the public endpoint")
		return
	}

	if !rt.HasBucketSeg {
		if r.Method == http.MethodPut {
			notEmulated(w, r, "UpdateNamespaceMetadata is not emulated; the default S3 and Swift compartments are fixed")
			return
		}

		h.namespaceMetadata(w, r)

		return
	}

	switch r.Method {
	case http.MethodPost:
		h.createBucket(w, r)
	case http.MethodGet:
		h.listBuckets(w, r)
	default:
		methodNotAllowed(w, r)
	}
}

// serveBucket dispatches everything addressed at one bucket.
func (h *Handler) serveBucket(w http.ResponseWriter, r *http.Request, rt *route) {
	switch rt.Sub {
	case "":
		h.serveBucketItem(w, r, rt.Bucket)
	case subObjects:
		h.serveObjects(w, r, rt)
	case subUploads:
		h.serveUploads(w, r, rt)
	case subPARs:
		h.servePARs(w, r, rt)
	case subActions:
		h.serveAction(w, r, rt)
	case subRetentionRules:
		h.serveRetentionRules(w, r, rt)
	case subObjectVersions:
		h.listObjectVersions(w, r, rt.Bucket)
	case subLifecycle:
		h.serveLifecycle(w, r, rt.Bucket)
	case subReplicationPolicies, subReplicationSources:
		notEmulated(w, r, "replication is not emulated; CloudEmu runs a single region")
	default:
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.NotFound, "unknown collection "+rt.Sub))
	}
}

// serveAction dispatches the bucket-level actions.
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rt *route) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, r)
		return
	}

	action := rt.Rest
	if strings.HasPrefix(action, actionReencrypt+"/") {
		action = actionReencrypt
	}

	switch action {
	case actionRename:
		h.renameObject(w, r, rt.Bucket)
	case actionCopy:
		h.copyObject(w, r, rt.Bucket)
	case actionUpdateTier:
		h.updateStorageTier(w, r, rt.Bucket)
	case actionReencrypt:
		notEmulated(w, r, "reencrypt is not emulated; CloudEmu holds no per-object key material to re-wrap")
	case actionRestoreObjects:
		notEmulated(w, r, "restoreObjects is not emulated; archived objects are readable directly")
	case actionBatchDelete:
		notEmulated(w, r, "batchDeleteObjects is not emulated; delete objects one at a time")
	case actionMakeWritable:
		notEmulated(w, r, "makeBucketWritable is not emulated; replication never makes a bucket read-only here")
	default:
		ocirest.WriteDriverError(w, r, cerrors.New(cerrors.NotFound, "unknown action "+rt.Rest))
	}
}

func notEmulated(w http.ResponseWriter, r *http.Request, msg string) {
	ocirest.WriteDriverError(w, r, cerrors.New(cerrors.Unimplemented, msg))
}

func methodNotAllowed(w http.ResponseWriter, r *http.Request) {
	ocirest.WriteDriverError(w, r, cerrors.NewReason(cerrors.Unimplemented, ocirest.ReasonMethodNotAllowed,
		r.Method+" is not allowed on "+r.URL.Path))
}

// errVersioningUnsupported reports a driver that keeps no version history.
func errVersioningUnsupported() error {
	return cerrors.New(cerrors.Unimplemented, "the wired storage driver does not retain object versions")
}
