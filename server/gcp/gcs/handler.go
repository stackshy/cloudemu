// Package gcs implements the Google Cloud Storage JSON REST API as a
// server.Handler. Real cloud.google.com/go/storage clients configured with a
// custom endpoint hit this handler the same way they hit
// storage.googleapis.com.
//
// Supported operations (parity with AWS S3):
//
//	POST   /storage/v1/b?project={p}                    : create bucket
//	GET    /storage/v1/b?project={p}                    : list buckets
//	GET    /storage/v1/b/{bucket}                       : get bucket
//	DELETE /storage/v1/b/{bucket}                       : delete bucket
//	POST   /upload/storage/v1/b/{bucket}/o?uploadType=media&name={obj}  : upload object
//	POST   /upload/storage/v1/b/{bucket}/o?uploadType=resumable         : resumable upload
//	POST   /resumable/upload/storage/v1/b/{bucket}/o?uploadType=resumable : the same, as gcloud sends it
//	GET    /storage/v1/b/{bucket}/o                     : list objects
//	GET    /storage/v1/b/{bucket}/o/{obj}               : get object metadata
//	GET    /storage/v1/b/{bucket}/o/{obj}?alt=media     : download object (honors Range)
//	DELETE /storage/v1/b/{bucket}/o/{obj}               : delete object
//	POST   /storage/v1/b/{bucket}/o/{obj}/rewriteTo/b/{dst}/o/{dstObj}  : copy
//	POST   /storage/v1/b/{srcBucket}/o/{srcObj}/copyTo/b/{dst}/o/{dstObj}  : legacy copy
package gcs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	contentTypeJSON   = "application/json"
	contentTypeBinary = "application/octet-stream"
	jsonAPIPrefix     = "/storage/v1/"
	uploadAPIPrefix   = "/upload/storage/v1/"

	// resumablePathPrefix is what gcloud puts in front of uploadAPIPrefix for
	// resumable uploads.
	resumablePathPrefix = "/resumable"

	// uploadTypeMedia is single-part raw-body upload.
	uploadTypeMedia = "media"
	// uploadTypeMultipart is JSON metadata + payload.
	uploadTypeMultipart = "multipart"
	// uploadTypeResumable is a session-based chunked upload (Content-Range PUTs).
	uploadTypeResumable = "resumable"

	kindObjects = "storage#objects"
	altMedia    = "media"

	// statusResumeIncomplete (308) tells a resumable client the server has the
	// bytes so far and expects more chunks.
	statusResumeIncomplete = http.StatusPermanentRedirect

	// rangeTotalUnknown marks a Content-Range whose total ("*") isn't yet known.
	rangeTotalUnknown = -1

	// maxPutBodyBytes caps single-request uploads. Real GCS supports up to
	// 5 TiB but we use 5 GiB to mirror our S3 cap.
	maxPutBodyBytes = 5 << 30

	// pathBucketAndKey is the number of path segments in a /{bucket}/{key} URL.
	pathBucketAndKey = 2
	// pathBOObj is /b/{bucket}/o/{obj} = 4 segments under jsonAPIPrefix.
	pathBOObj = 4
	// pathBucket is /b/{bucket} = 2 segments.
	pathBucket = 2
	// pathBO is /b/{bucket}/o = 3 segments.
	pathBO = 3

	// collectionProjects is the /projects/{project}/... top-level collection.
	collectionProjects = "projects"
	// subresIAM is the /b/{bucket}/iam sub-collection segment.
	subresIAM = "iam"
	// subresNotificationConfigs is the /b/{bucket}/notificationConfigs segment.
	subresNotificationConfigs = "notificationConfigs"
	// subresAnywhereCaches is the /b/{bucket}/anywhereCaches sub-collection
	// segment. cloudemu does not model Anywhere Cache instances, but the list
	// endpoint must answer 200 with an empty set: the Terraform google provider
	// lists anywhere caches during force_destroy and aborts its object cleanup
	// (leaving the bucket non-empty) if that call errors instead of returning a
	// list.
	subresAnywhereCaches = "anywhereCaches"
	subresManagedFolders = "managedFolders"
	// defaultLocation / defaultStorageClass are the GCS defaults a bucket reads
	// back when none was set at create.
	defaultLocation     = "US"
	defaultStorageClass = "STANDARD"

	// defaultProjectNumber is the numeric project number every bucket reports.
	// Real GCS always includes a non-zero projectNumber on the bucket resource;
	// cloudemu doesn't model per-project numeric identifiers (buckets aren't
	// project-scoped internally), so every bucket reports this fixed
	// placeholder, mirroring the emulator's other fixed default account/project
	// identifiers (e.g. config.Options.AccountID's "123456789012" default).
	defaultProjectNumber = "123456789012"
)

// bucketOwner is the optional backend capability that names the project owning
// a bucket.
type bucketOwner interface {
	BucketProject(ctx context.Context, name string) (string, error)
}

// Handler serves GCS JSON REST requests against a storage.Bucket driver.
type Handler struct {
	bucket storagedriver.Bucket
	// ext is the optional GCS-specific capability (nil when the backing driver
	// doesn't implement it), covering preconditions, generation, compose,
	// object patch, versioned listing, and bucket location/IAM/metageneration.
	ext storagedriver.GCSExtensions

	// lifecycle is the optional capability that persists a bucket's lifecycle
	// configuration verbatim (every rule condition), nil when the backing driver
	// only supports the age-only portable driver.LifecycleConfig.
	lifecycle lifecycleRawStore

	// iamCfg is the optional capability that persists a bucket's iamConfiguration
	// (Uniform Bucket-Level Access + Public Access Prevention); nil falls back to
	// the read-only GCS defaults.
	iamCfg iamConfigStore

	// hmac is the optional capability backing project-scoped service-account HMAC
	// keys; nil makes the /projects/{p}/hmacKeys endpoints report not-implemented.
	hmac hmacKeyStore

	// acl is the optional capability persisting bucket, default object and object
	// ACLs; nil makes those endpoints report not-implemented.
	acl aclStore

	// retention is the optional capability persisting a bucket's retention policy
	// (WORM); nil makes retentionPolicy absent and unsettable.
	retention retentionStore

	// owner is the optional capability naming the project that owns a bucket,
	// used to scope buckets.list. nil lists every bucket under any project.
	owner bucketOwner

	// softDelete, rewriter, composer, settings and keys are optional
	// capabilities for soft delete, rewrite, compose properties, extra bucket
	// settings and customer-supplied keys.
	softDelete softDeleteStore
	rewriter   objectRewriter
	composer   attrComposer
	settings   settingsStore
	keys       keyVerifier

	// publisher emits object-change events to Pub/Sub for matching bucket
	// notification configs. Nil (the default) makes object events a no-op, so
	// object writes/deletes still succeed without Pub/Sub wired.
	publisher TopicPublisher

	// functionInvoker delivers an object-change event directly to every gen2
	// Cloud Function whose Cloud Storage eventTrigger is bound to the bucket,
	// the Eventarc-backed delivery a real gen2 storage trigger uses, independent
	// of the legacy notificationConfig -> Pub/Sub -> function chain publisher
	// drives above. Nil (the default) makes gen2 storage-trigger delivery a
	// no-op, so object writes/deletes still succeed without it wired.
	functionInvoker FunctionInvoker

	// resumable holds in-progress resumable-upload sessions keyed by upload id.
	// A session buffers the object's bytes as Content-Range chunks arrive over
	// successive requests, committed through the normal object-write path on the
	// final chunk.
	// This is a pure wire-protocol concern (Content-Range chunking, 308 replies,
	// session URIs) with no analog in the portable driver, so it lives here.
	resumableMu sync.Mutex
	resumable   map[string]*resumableSession
}

// resumableSession is one in-progress resumable upload: the target and the
// captured insert-time metadata plus the bytes accumulated so far.
type resumableSession struct {
	bucket      string
	name        string
	contentType string
	metadata    map[string]string
	attrs       *storagedriver.GCSObjectAttrs
	// pre holds the write preconditions sent when the session was started.
	pre storagedriver.GCSPrecondition

	mu  sync.Mutex
	buf []byte
}

// New returns a GCS handler backed by b.
func New(b storagedriver.Bucket) *Handler {
	ext, _ := b.(storagedriver.GCSExtensions)
	lifecycle, _ := b.(lifecycleRawStore)
	iamCfg, _ := b.(iamConfigStore)
	hmac, _ := b.(hmacKeyStore)
	retention, _ := b.(retentionStore)
	acl, _ := b.(aclStore)
	owner, _ := b.(bucketOwner)

	softDelete, _ := b.(softDeleteStore)
	rewriter, _ := b.(objectRewriter)
	composer, _ := b.(attrComposer)
	settings, _ := b.(settingsStore)
	keys, _ := b.(keyVerifier)

	return &Handler{
		softDelete: softDelete,
		rewriter:   rewriter,
		composer:   composer,
		settings:   settings,
		keys:       keys,

		bucket:    b,
		ext:       ext,
		lifecycle: lifecycle,
		iamCfg:    iamCfg,
		hmac:      hmac,
		retention: retention,
		acl:       acl,
		owner:     owner,
		resumable: make(map[string]*resumableSession),
	}
}

// uploadPath returns the part of an upload URL path after its API prefix, and
// whether p is an upload path at all.
func uploadPath(p string) (rest string, ok bool) {
	return strings.CutPrefix(strings.TrimPrefix(p, resumablePathPrefix), uploadAPIPrefix)
}

// Matches returns true for /storage/v1/, the upload paths, and direct
// /{bucket}/{object} media URLs (used by Reader.NewRangeReader).
func (*Handler) Matches(r *http.Request) bool {
	p := r.URL.Path

	if strings.HasPrefix(p, downloadAPIPrefix) {
		return true
	}

	if _, isUpload := uploadPath(p); isUpload || strings.HasPrefix(p, jsonAPIPrefix) {
		return true
	}

	// Direct media URLs are /{bucket}/{object}. Two or more path segments
	// suffices, but not when the first segment is a reserved API prefix
	// (v1, v2, sql, compute, …): those are other services' endpoints that no
	// earlier handler claimed, and swallowing them here yields a misleading
	// "bucket \"v1\" not found" instead of a clean not-implemented/not-found.
	trimmed := strings.TrimPrefix(p, "/")
	parts := strings.SplitN(trimmed, "/", pathBucketAndKey)

	if len(parts) != pathBucketAndKey || parts[0] == "" || parts[1] == "" {
		return false
	}

	return !isReservedAPIPrefix(parts[0])
}

// isReservedAPIPrefix reports whether a first path segment is a Google API
// version/service prefix rather than a plausible bucket name. GCS bucket names
// are lowercase and never collide with these in practice.
func isReservedAPIPrefix(seg string) bool {
	switch seg {
	case "sql", "compute", "dns", "upload", "storage", "download", "batch", "_cloudemu":
		return true
	}

	// A whole-segment API version token (v1, v3, v1beta4, v2beta), but not a
	// bucket that merely starts that way (e.g. "v2-assets", "v1data").
	return isVersionToken(seg)
}

// isVersionToken reports whether seg is exactly an API version like v1, v3,
// v1beta4, v2beta: "v" + digits, optionally a beta/alpha qualifier, nothing
// else. A hyphen or other suffix (a real bucket name) is not a version.
func isVersionToken(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' || seg[1] < '0' || seg[1] > '9' {
		return false
	}

	i := 1
	for i < len(seg) && seg[i] >= '0' && seg[i] <= '9' {
		i++
	}

	rest := seg[i:]

	return rest == "" || strings.HasPrefix(rest, "beta") || strings.HasPrefix(rest, "alpha")
}

// ServeHTTP routes the request based on URL path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(withDeliveryDepth(r))
	r = fromDownloadPath(r)

	if rest, ok := uploadPath(r.URL.Path); ok {
		h.upload(w, r, rest)
		return
	}

	// Direct media URLs (/{bucket}/{object}), used by NewRangeReader for
	// downloads bypassing the JSON API.
	if !strings.HasPrefix(r.URL.Path, jsonAPIPrefix) {
		h.directMedia(w, r)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, jsonAPIPrefix)
	parts := strings.Split(rest, "/")

	if len(parts) > 0 && parts[0] == collectionProjects {
		h.projectRoute(w, r, parts)
		return
	}

	h.serveBucketAPI(w, r, parts)
}

// serveBucketAPI dispatches the /storage/v1/b[/...] bucket + object JSON API
// routes.
func (h *Handler) serveBucketAPI(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 0 || parts[0] != "b" {
		writeError(w, http.StatusNotFound, "notFound", "unknown collection")
		return
	}

	switch len(parts) {
	case 1:
		h.bucketCollection(w, r)
	case pathBucket:
		h.bucketResource(w, r, parts[1])
	case pathBO:
		h.serveBucketSubcollection(w, r, parts)
	default:
		h.serveBucketSubresource(w, r, parts)
	}
}

// serveBucketSubcollection routes /b/{bucket}/{o|iam|notificationConfigs}.
func (h *Handler) serveBucketSubcollection(w http.ResponseWriter, r *http.Request, parts []string) {
	switch parts[2] {
	case "o":
		h.listObjects(w, r, parts[1])
	case subresIAM:
		h.bucketIAM(w, r, parts[1])
	case subresNotificationConfigs:
		h.notificationCollection(w, r, parts[1])
	case subresAnywhereCaches:
		h.listEmptyCollection(w, r, parts[1], "storage#anywhereCaches")
	case subresManagedFolders:
		h.listEmptyCollection(w, r, parts[1], "storage#managedFolders")
	case subresACL:
		h.aclCollection(w, r, aclTarget{bucket: parts[1], scope: aclScopeBucket})
	case subresDefaultObjectACL:
		h.aclCollection(w, r, aclTarget{bucket: parts[1], scope: aclScopeDefaultObject})
	case "lockRetentionPolicy":
		h.lockRetentionPolicy(w, r, parts[1])
	case "storageLayout":
		h.getStorageLayout(w, r, parts[1])
	default:
		writeError(w, http.StatusNotFound, "notFound", "unknown sub-collection")
	}
}

// storageLayoutResponse is the buckets.getStorageLayout response.
type storageLayoutResponse struct {
	Kind                  string                `json:"kind"`
	Bucket                string                `json:"bucket"`
	Location              string                `json:"location"`
	LocationType          string                `json:"locationType"`
	HierarchicalNamespace hierarchicalNamespace `json:"hierarchicalNamespace"`
}

type hierarchicalNamespace struct {
	Enabled bool `json:"enabled"`
}

// getStorageLayout serves GET /b/{bucket}/storageLayout, which gcloud calls
// before an upload. cloudemu buckets never have a hierarchical namespace.
func (h *Handler) getStorageLayout(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	buckets, err := h.bucket.ListBuckets(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	for _, b := range buckets {
		if b.Name == name {
			view := h.bucketView(r, b.Name, b.CreatedAt)
			writeJSON(w, http.StatusOK, storageLayoutResponse{
				Kind:         "storage#storageLayout",
				Bucket:       name,
				Location:     view.Location,
				LocationType: view.LocationType,
			})

			return
		}
	}

	writeError(w, http.StatusNotFound, "notFound", "bucket "+name+" not found")
}

// serveBucketSubresource routes the deep paths: /b/{bucket}/o/{obj}[/...],
// /b/{bucket}/iam/testPermissions, and /b/{bucket}/notificationConfigs/{id}.
func (h *Handler) serveBucketSubresource(w http.ResponseWriter, r *http.Request, parts []string) {
	switch {
	case parts[2] == "o":
		h.objectOp(w, r, parts[1], strings.Join(parts[3:], "/"))
	case parts[2] == subresIAM && parts[3] == "testPermissions":
		h.testIAMPermissions(w, r, parts[1])
	case parts[2] == subresAnywhereCaches && parts[3] == "":
		// The Go storage client appends a trailing slash to the list URL
		// (b/{bucket}/anywhereCaches/), which splits into a trailing empty
		// segment; route it to the same empty-list handler.
		h.listEmptyCollection(w, r, parts[1], "storage#anywhereCaches")
	case parts[2] == subresManagedFolders && parts[3] == "":
		h.listEmptyCollection(w, r, parts[1], "storage#managedFolders")
	case parts[2] == subresNotificationConfigs:
		h.notificationResourceOp(w, r, parts[1], parts[3])
	case parts[2] == subresACL && len(parts) == pathACLEntity:
		h.aclEntity(w, r, aclTarget{bucket: parts[1], scope: aclScopeBucket}, parts[3])
	case parts[2] == subresDefaultObjectACL && len(parts) == pathACLEntity:
		h.aclEntity(w, r, aclTarget{bucket: parts[1], scope: aclScopeDefaultObject}, parts[3])
	default:
		writeError(w, http.StatusNotFound, "notFound", "unknown sub-collection")
	}
}

func (h *Handler) bucketCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createBucket(w, r)
	case http.MethodGet:
		h.listBuckets(w, r)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

func (h *Handler) bucketResource(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		h.getBucket(w, r, name)
	case http.MethodPatch, http.MethodPut:
		h.patchBucket(w, r, name)
	case http.MethodDelete:
		h.deleteBucket(w, r, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// decodeCreateBucket validates a buckets.insert request: the required project
// query parameter, a JSON body and a bucket name.
func decodeCreateBucket(w http.ResponseWriter, r *http.Request) (bucketResource, bool) {
	var body bucketResource

	if r.URL.Query().Get("project") == "" {
		writeError(w, http.StatusBadRequest, "required", "Required parameter: project")
		return body, false
	}

	if !decodeJSON(w, r, &body) {
		return body, false
	}

	if body.Name == "" {
		writeError(w, http.StatusBadRequest, "invalid", "bucket name required")
		return body, false
	}

	return body, true
}

func (h *Handler) createBucket(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeCreateBucket(w, r)
	if !ok {
		return
	}

	// The bucket belongs to the ?project= the caller named. The name itself
	// stays globally unique, so a create in another project still conflicts.
	r = r.WithContext(projectctx.WithProject(r.Context(), r.URL.Query().Get("project")))

	if err := h.bucket.CreateBucket(r.Context(), body.Name); err != nil {
		writeErr(w, err)
		return
	}

	// Persist configuration supplied at create so it round-trips on read.
	if body.Versioning != nil {
		_ = h.bucket.SetBucketVersioning(r.Context(), body.Name, body.Versioning.Enabled)
	}

	if body.Lifecycle != nil {
		_ = h.putLifecycle(r.Context(), body.Name, body.Lifecycle)
	}

	if body.Cors != nil {
		_ = h.putCORS(r.Context(), body.Name, body.Cors)
	}

	// A rejected location, storage class, label, setting or ACL (bad value, bad predefinedAcl, any ACL on
	// a UBLA bucket) fails the whole insert, so the half-created bucket is removed.
	if err := h.applyCreateSettings(r, &body); err != nil {
		_ = h.bucket.DeleteBucket(r.Context(), body.Name)

		writePreconditionOrErr(w, err)

		return
	}

	writeResource(w, r, h.bucketView(r, body.Name, time.Now().UTC().Format(time.RFC3339)))
}

const (
	// defaultMaxBuckets is the buckets.list page size when maxResults is unset.
	defaultMaxBuckets = 1000
	// defaultMaxObjects is the objects.list page size when maxResults is unset.
	defaultMaxObjects = 1000
)

// listBuckets serves buckets.list. As in real GCS, project is required and only
// that project's buckets are listed, sorted by name, filtered by prefix and
// paged by maxResults and pageToken (the token is the next bucket name).
func (h *Handler) listBuckets(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	project := q.Get("project")
	if project == "" {
		writeError(w, http.StatusBadRequest, "required", "Required parameter: project")
		return
	}

	limit, err := pageSize(q, defaultMaxBuckets)
	if err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	limit = min(limit, defaultMaxBuckets)

	buckets, err := h.bucket.ListBuckets(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	prefix, token := q.Get("prefix"), q.Get("pageToken")
	out := bucketsListResponse{Kind: "storage#buckets"}

	for _, b := range buckets {
		if !strings.HasPrefix(b.Name, prefix) || b.Name < token || !h.ownedBy(r.Context(), b.Name, project) {
			continue
		}

		if len(out.Items) == limit {
			out.NextPageToken = b.Name
			break
		}

		out.Items = append(out.Items, h.bucketView(r, b.Name, b.CreatedAt))
	}

	writeResource(w, r, out)
}

// ownedBy reports whether bucket name belongs to project. A backend without
// bucket ownership treats every bucket as the caller's.
func (h *Handler) ownedBy(ctx context.Context, name, project string) bool {
	if h.owner == nil {
		return true
	}

	owner, err := h.owner.BucketProject(ctx, name)

	return err == nil && owner == project
}

func (h *Handler) getBucket(w http.ResponseWriter, r *http.Request, name string) {
	buckets, err := h.bucket.ListBuckets(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	for _, b := range buckets {
		if b.Name != name {
			continue
		}

		status, short, pErr := h.bucketReadPrecondition(r, name)
		if pErr != nil {
			writePreconditionOrErr(w, pErr)
			return
		}

		if short {
			writeConditionalRead(w, status)
			return
		}

		writeResource(w, r, h.bucketView(r, b.Name, b.CreatedAt))

		return
	}

	writeError(w, http.StatusNotFound, "notFound", "bucket "+name+" not found")
}

// bucketView builds the bucket JSON with its configured versioning, labels,
// location, storage class, lifecycle, IAM config, and metageneration/etag/
// updated reflected. Real GCS returns these, and the driver stores them so a
// read must surface them instead of a hardcoded US/STANDARD default.
func (h *Handler) bucketView(r *http.Request, name, created string) bucketResource {
	location, storageClass, metageneration, updated := h.resolveBucketAttrs(r, name, created)

	res := bucketResource{
		Kind:             "storage#bucket",
		ID:               name,
		Name:             name,
		ProjectNumber:    defaultProjectNumber,
		SelfLink:         selfLink(r, "/storage/v1/b/"+name),
		Location:         location,
		LocationType:     locationType(location),
		StorageClass:     storageClass,
		Metageneration:   strconv.FormatInt(metageneration, 10),
		Etag:             bucketETag(metageneration),
		TimeCreated:      created,
		Updated:          updated,
		IamConfiguration: h.iamConfigView(r.Context(), name),
	}

	h.withBucketACLs(r, &res)
	h.withBucketSettings(r.Context(), name, &res)

	if v := h.versioningView(r.Context(), name); v != nil {
		res.Versioning = v
	}

	if labels, err := h.bucket.GetBucketTagging(r.Context(), name); err == nil && len(labels) > 0 {
		res.Labels = labels
	}

	if lc := h.lifecycleView(r.Context(), name); lc != nil {
		res.Lifecycle = lc
	}

	if rp := h.retentionView(r.Context(), name); rp != nil {
		res.RetentionPolicy = rp
	}

	if cors := h.corsView(r.Context(), name); cors != nil {
		res.Cors = cors
	}

	return res
}

// resolveBucketAttrs returns the bucket's location, storage class,
// metageneration, and updated timestamp, falling back to the GCS defaults when
// the backing driver doesn't record them.
func (h *Handler) resolveBucketAttrs(
	r *http.Request, name, created string,
) (location, storageClass string, metageneration int64, updated string) {
	location, storageClass, metageneration, updated = defaultLocation, defaultStorageClass, 1, created

	if h.ext == nil {
		return location, storageClass, metageneration, updated
	}

	attrs, err := h.ext.BucketAttrsGCS(r.Context(), name)
	if err != nil {
		return location, storageClass, metageneration, updated
	}

	if attrs.Location != "" {
		location = attrs.Location
	}

	if attrs.StorageClass != "" {
		storageClass = attrs.StorageClass
	}

	if attrs.Metageneration > 0 {
		metageneration = attrs.Metageneration
	}

	if attrs.Updated != "" {
		updated = attrs.Updated
	}

	return location, storageClass, metageneration, updated
}

// versioningView renders the bucket's versioning sub-resource, or nil when it
// should be omitted. Real GCS omits versioning entirely for a bucket that has
// never had it configured, but returns {enabled:false} once it has been
// disabled. So a Terraform `versioning { enabled = false }` block does not
// perpetually diff. The GCSExtensions capability tracks the "ever set" bit; the
// fallback path (no capability) can only emit when versioning is enabled.
func (h *Handler) versioningView(ctx context.Context, name string) *bucketVersioning {
	if h.ext != nil {
		if attrs, err := h.ext.BucketAttrsGCS(ctx, name); err == nil && attrs.VersioningSet {
			return &bucketVersioning{Enabled: attrs.Versioning}
		}

		return nil
	}

	if enabled, err := h.bucket.GetBucketVersioning(ctx, name); err == nil && enabled {
		return &bucketVersioning{Enabled: true}
	}

	return nil
}

// locationType classifies a GCS location as a multi-region, a predefined
// dual-region or a region, which real GCS reports in the locationType field.
func locationType(location string) string {
	switch strings.ToUpper(location) {
	case "US", "EU", "ASIA":
		return "multi-region"
	case "ASIA1", "EUR4", "EUR5", "EUR7", "EUR8", "NAM4":
		return "dual-region"
	default:
		return "region"
	}
}

// patchBucket applies a bucket configuration update (versioning, labels,
// lifecycle, IAM config, retention, CORS), which real clients set via
// Buckets.Patch/Update. Without this the driver's mutable capabilities are
// unreachable over the wire.
func (h *Handler) patchBucket(w http.ResponseWriter, r *http.Request, name string) {
	raw, ok := readBody(w, r)
	if !ok {
		return
	}

	var body bucketResource
	if err := json.Unmarshal(raw, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}

	if err := h.checkBucketUpdate(r, name, &body); err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	applyExplicitNulls(r.Method, raw, &body)

	if err := h.applyBucketLabels(r, name, &body, raw); err != nil {
		writeErr(w, err)
		return
	}

	if err := h.applyBucketConfig(r.Context(), name, &body); err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	if err := h.applyBucketSettings(r, name, &body, raw); err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	if err := h.applyBucketACLs(r, name, &body); err != nil {
		writeErr(w, err)
		return
	}

	if h.ext != nil {
		if body.StorageClass != "" {
			_ = h.ext.SetBucketAttrsGCS(r.Context(), name, "", body.StorageClass)
		}

		_ = h.ext.TouchBucket(r.Context(), name)
	}

	writeResource(w, r, h.bucketView(r, name, h.bucketCreated(r.Context(), name)))
}

// checkBucketUpdate evaluates the preconditions of a bucket update and rejects
// a bad storage class or bad encryption settings before any part of the update
// is applied.
func (h *Handler) checkBucketUpdate(r *http.Request, name string, body *bucketResource) error {
	if err := h.checkBucketMetagenerationPrecondition(r, name); err != nil {
		return err
	}

	if h.settings == nil {
		return nil
	}

	if err := h.settings.ValidateStorageClassGCS(body.StorageClass); err != nil {
		return err
	}

	return h.settings.ValidateEncryptionGCS(body.Encryption)
}

// applyBucketLabels updates labels for a buckets.patch (merge) or, for PUT, a
// buckets.update (replace, see resetForUpdate).
func (h *Handler) applyBucketLabels(r *http.Request, name string, body *bucketResource, raw []byte) error {
	if r.Method == http.MethodPut {
		return h.resetForUpdate(r.Context(), name, body)
	}

	return h.applyLabelPatch(r.Context(), name, raw)
}

// resetForUpdate gives Buckets.update (PUT) replace semantics for the
// configuration cloudemu stores: labels are replaced by the body's labels and
// versioning, lifecycle and CORS that the body omits revert to unset. The
// retention policy and iamConfiguration are left alone, as a locked policy
// cannot be removed by an update.
func (h *Handler) resetForUpdate(ctx context.Context, name string, body *bucketResource) error {
	if err := h.bucket.PutBucketTagging(ctx, name, body.Labels); err != nil {
		return err
	}

	if body.Versioning == nil {
		body.Versioning = &bucketVersioning{}
	}

	if body.Lifecycle == nil {
		body.Lifecycle = &bucketLifecycle{}
	}

	if body.Cors == nil {
		body.Cors = []corsRule{}
	}

	return nil
}

// applyLabelPatch merges the labels field of a Buckets.patch body into the
// bucket's existing labels using GCS merge-patch semantics: a key mapped to a
// value is set/overwritten, a key mapped to JSON null is removed, and keys not
// present in the patch are left untouched. A labels field that is itself null
// removes every label (gcloud --clear-labels). The field is decoded from the
// raw body separately (map[string]*string) so a null value is distinguishable
// from an empty string. The SDK/Terraform delete a label by sending null.
func (h *Handler) applyLabelPatch(ctx context.Context, name string, raw []byte) error {
	var patch struct {
		Labels json.RawMessage `json:"labels"`
	}

	if err := json.Unmarshal(raw, &patch); err != nil {
		return err
	}

	if len(patch.Labels) == 0 {
		return nil
	}

	var labels map[string]*string
	if err := json.Unmarshal(patch.Labels, &labels); err != nil {
		return err
	}

	if labels == nil {
		return h.bucket.DeleteBucketTagging(ctx, name)
	}

	merged := map[string]string{}

	if existing, err := h.bucket.GetBucketTagging(ctx, name); err == nil {
		for k, v := range existing {
			merged[k] = v
		}
	}

	for k, v := range labels {
		if v == nil {
			delete(merged, k)
			continue
		}

		merged[k] = *v
	}

	return h.bucket.PutBucketTagging(ctx, name, merged)
}

// readBody reads and returns the request body (bounded), writing a 400 and
// returning ok=false on a read error.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPutBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "could not read body")
		return nil, false
	}

	return raw, true
}

// checkBucketMetagenerationPrecondition evaluates the Buckets.patch/update
// ifMetagenerationMatch/ifMetagenerationNotMatch query preconditions against
// the bucket's current metageneration, mirroring the 412 conditionNotMet
// semantics real GCS applies to bucket updates (the object write path already
// enforces the equivalent generation/metageneration preconditions). A bucket
// that does not exist is a NotFound error, whatever the condition.
func (h *Handler) checkBucketMetagenerationPrecondition(r *http.Request, name string) error {
	pre, err := bucketPrecondition(r.URL.Query())
	if err != nil {
		return err
	}

	if !h.bucketExists(r, name) {
		return cerrors.Newf(cerrors.NotFound, "bucket %s not found", name)
	}

	metageneration := h.bucketMetageneration(r.Context(), name)

	if want := pre.IfMetagenerationMatch; want != nil && metageneration != *want {
		return &storagedriver.GCSPreconditionError{Message: "conditionNotMet: " + paramIfMetagenerationMatch}
	}

	if want := pre.IfMetagenerationNotMatch; want != nil && metageneration == *want {
		return &storagedriver.GCSPreconditionError{Message: "conditionNotMet: " + paramIfMetagenerationNotMatch}
	}

	return nil
}

// bucketMetageneration returns name's current metageneration, defaulting to 1
// when the backing driver doesn't record one (the same fallback
// resolveBucketAttrs uses for a fresh or driver-untracked bucket).
func (h *Handler) bucketMetageneration(ctx context.Context, name string) int64 {
	if h.ext == nil {
		return 1
	}

	attrs, err := h.ext.BucketAttrsGCS(ctx, name)
	if err != nil || attrs.Metageneration <= 0 {
		return 1
	}

	return attrs.Metageneration
}

// applyBucketConfig applies the mutable configuration fields present in a
// Buckets.patch/update body (versioning, lifecycle, iamConfiguration,
// retentionPolicy, cors), each only when supplied. Labels are handled
// separately by applyLabelPatch (merge-patch with null-delete). It returns the
// first error encountered. Each field is guarded by a small closure so adding
// another configuration field does not raise the function's cyclomatic
// complexity.
func (h *Handler) applyBucketConfig(ctx context.Context, name string, body *bucketResource) error {
	appliers := []func() error{
		func() error {
			if body.Versioning == nil {
				return nil
			}

			return h.bucket.SetBucketVersioning(ctx, name, body.Versioning.Enabled)
		},
		func() error {
			if body.Lifecycle == nil {
				return nil
			}

			return h.putLifecycle(ctx, name, body.Lifecycle)
		},
		func() error {
			if body.IamConfiguration == nil {
				return nil
			}

			return h.applyIAMConfig(ctx, name, body.IamConfiguration)
		},
		func() error {
			if body.RetentionPolicy == nil {
				return nil
			}

			return h.applyRetention(ctx, name, body.RetentionPolicy)
		},
		func() error {
			if body.Cors == nil {
				return nil
			}

			return h.putCORS(ctx, name, body.Cors)
		},
	}

	for _, apply := range appliers {
		if err := apply(); err != nil {
			return err
		}
	}

	return nil
}

func (h *Handler) deleteBucket(w http.ResponseWriter, r *http.Request, name string) {
	if err := h.checkBucketMetagenerationPrecondition(r, name); err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	if err := h.bucket.DeleteBucket(r.Context(), name); err != nil {
		// Real GCS answers a non-empty-bucket delete with 409 reason "notEmpty"
		// and a fixed human message, not the generic "conflict" reason writeErr
		// uses for FailedPrecondition elsewhere (e.g. the retention-lock path).
		if cerrors.IsFailedPrecondition(err) {
			writeError(w, http.StatusConflict, "notEmpty", "The bucket you tried to delete was not empty.")
			return
		}

		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// listEmptyCollection serves the list of a bucket sub-collection cloudemu does
// not model (Anywhere Caches, managed folders). Terraform force_destroy and
// `gcloud storage rm -r` list these before deleting a bucket, so an empty 200
// lets them finish.
func (h *Handler) listEmptyCollection(w http.ResponseWriter, r *http.Request, bucket, kind string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	if !h.bucketExists(r, bucket) {
		writeError(w, http.StatusNotFound, "notFound", "bucket "+bucket+" not found")
		return
	}

	writeJSON(w, http.StatusOK, emptyListResponse{Kind: kind})
}

// bucketIAM serves /b/{bucket}/iam: GET returns the bucket's IAM policy (a
// default empty policy when none was set), PUT replaces it.
func (h *Handler) bucketIAM(w http.ResponseWriter, r *http.Request, name string) {
	if !h.bucketExists(r, name) {
		writeError(w, http.StatusNotFound, "notFound", "bucket "+name+" not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getBucketIAM(w, r, name)
	case http.MethodPut:
		h.setBucketIAM(w, r, name)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

func (h *Handler) getBucketIAM(w http.ResponseWriter, r *http.Request, name string) {
	requested, err := requestedPolicyVersion(r.URL.Query())
	if err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	if h.ext != nil {
		if raw, pErr := h.ext.BucketIAMPolicy(r.Context(), name); pErr == nil {
			if requested < conditionalPolicyVersion && hasIAMConditions(raw) {
				writeError(w, http.StatusBadRequest, reasonInvalidParameter, fmt.Sprintf(
					"%s is %d, but the policy of bucket %s has IAM Conditions, which need version %d or greater.",
					paramRequestedPolicyVersion, requested, name, conditionalPolicyVersion))

				return
			}

			writeRawJSON(w, raw)
			return
		}
	}

	writeJSON(w, http.StatusOK, defaultIAMPolicy(name))
}

func (h *Handler) setBucketIAM(w http.ResponseWriter, r *http.Request, name string) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPutBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "could not read body")
		return
	}

	// Validate it is a JSON policy before storing.
	var policy iamPolicyResource
	if uErr := json.Unmarshal(raw, &policy); uErr != nil {
		writeError(w, http.StatusBadRequest, "invalid", uErr.Error())
		return
	}

	version := policy.Version
	if version == 0 {
		version = defaultPolicyVersion
	}

	if version < conditionalPolicyVersion && hasIAMConditions(raw) {
		writeError(w, http.StatusBadRequest, "invalid", fmt.Sprintf(
			"The policy version is %d, but bindings with a condition need version %d or greater.",
			version, conditionalPolicyVersion))

		return
	}

	// Stamp the server-controlled kind/resourceId now; the etag placeholder
	// (the client's own, possibly stale, etag) is overwritten below by the
	// backend with the real, atomically minted value.
	prepared, sErr := stampIAMPolicy(raw, name, policy.Etag, version)
	if sErr != nil {
		writeError(w, http.StatusBadRequest, "invalid", sErr.Error())
		return
	}

	if h.ext == nil {
		writeRawJSON(w, prepared)
		return
	}

	// The etag precondition check and the write happen atomically in the
	// backend (one lock spans read-compare-write), so concurrent setIamPolicy
	// calls that all read the same etag can't all "win" the way a separate
	// getIamPolicy-then-setIamPolicy pair here would allow (a lost update).
	out, pErr := h.ext.CompareAndSetBucketIAMPolicy(r.Context(), name, policy.Etag, prepared)
	if pErr != nil {
		writePreconditionOrErr(w, pErr)
		return
	}

	writeRawJSON(w, out)
}

// stampIAMPolicy overwrites kind/resourceId/etag on the client-supplied
// policy document, which real GCS always sets itself, and records its version,
// while leaving every other field untouched.
func stampIAMPolicy(raw []byte, bucket, etag string, version int) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}

	doc["kind"] = "storage#policy"
	doc["resourceId"] = "projects/_/buckets/" + bucket
	doc["etag"] = etag
	doc["version"] = version

	if _, ok := doc["bindings"]; !ok {
		doc["bindings"] = []iamPolicyBind{}
	}

	return json.Marshal(doc)
}

// testIAMPermissions serves /b/{bucket}/iam/testPermissions: the mock grants
// every requested permission back.
func (h *Handler) testIAMPermissions(w http.ResponseWriter, r *http.Request, name string) {
	if !h.bucketExists(r, name) {
		writeError(w, http.StatusNotFound, "notFound", "bucket "+name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, testPermissionsResponse{
		Kind:        "storage#testIamPermissionsResponse",
		Permissions: r.URL.Query()["permissions"],
	})
}

func (h *Handler) bucketExists(r *http.Request, name string) bool {
	buckets, err := h.bucket.ListBuckets(r.Context())
	if err != nil {
		return false
	}

	for _, b := range buckets {
		if b.Name == name {
			return true
		}
	}

	return false
}

func defaultIAMPolicy(bucket string) iamPolicyResource {
	return iamPolicyResource{
		Kind:       "storage#policy",
		ResourceID: "projects/_/buckets/" + bucket,
		Version:    1,
		Bindings:   []iamPolicyBind{},
		Etag:       "CAE=",
	}
}

func writeRawJSON(w http.ResponseWriter, raw []byte) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	// raw is an IAM policy document validated as JSON before storage and served
	// as application/json, not HTML: no XSS surface.
	_, _ = w.Write(raw)
}

// upload handles POST /upload/storage/v1/b/{bucket}/o, dispatching on
// uploadType: media (raw body), multipart (JSON metadata + payload), and
// resumable (a session initialized here, then chunked Content-Range uploads
// that carry the issued upload_id). rest is the path after the upload prefix.
func (h *Handler) upload(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")

	if len(parts) < pathBO || parts[0] != "b" || parts[2] != "o" {
		writeError(w, http.StatusNotFound, "notFound", "unknown upload path")
		return
	}

	bucket := parts[1]
	q := r.URL.Query()

	// A resumable session's chunk uploads come back to this upload URL carrying
	// the upload_id issued at session init (the SDK sends them as POSTs with a
	// Content-Range). Route those to the chunk handler before dispatching on
	// uploadType (which the client echoes as "resumable").
	if uploadID := q.Get("upload_id"); uploadID != "" {
		if r.Method == http.MethodDelete {
			h.cancelResumable(w, uploadID)
			return
		}

		h.uploadResumableChunk(w, r, uploadID)
		return
	}

	uploadType := q.Get("uploadType")

	switch uploadType {
	case uploadTypeMedia:
		h.uploadMedia(w, r, bucket, q.Get("name"))
	case uploadTypeMultipart:
		h.uploadMultipart(w, r, bucket)
	case uploadTypeResumable:
		h.initResumable(w, r, bucket)
	default:
		writeError(w, http.StatusBadRequest, "invalid",
			"only uploadType=media, multipart or resumable supported (got "+uploadType+")")
	}
}

// initResumable starts a resumable upload session: it captures the object name
// and insert-time metadata from the POST (JSON body and/or query + upload
// headers), mints a session id, and returns 200 with a Location header giving
// the session URI the client PUTs chunks to.
func (h *Handler) initResumable(w http.ResponseWriter, r *http.Request, bucket string) {
	meta := h.readResumableInitMetadata(r)

	// The `name` query parameter overrides the metadata name when both are
	// present (GCS Objects: insert contract), and is the sole source when the
	// init body carries no metadata name.
	name := firstNonEmpty(r.URL.Query().Get("name"), meta.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "invalid", "name required for resumable upload")
		return
	}

	contentType := firstNonEmpty(meta.ContentType, r.Header.Get("X-Upload-Content-Type"), contentTypeBinary)

	sessionID := idgen.GenerateID("resumable-")

	attrs := uploadAttrs(&meta)
	if err := withCustomerKey(r, attrs); err != nil {
		writeErr(w, err)
		return
	}

	if !h.bucketExists(r, bucket) {
		writeError(w, http.StatusNotFound, "notFound", "bucket "+bucket+" not found")
		return
	}

	h.resumableMu.Lock()
	h.resumable[sessionID] = &resumableSession{
		bucket:      bucket,
		name:        name,
		contentType: contentType,
		metadata:    meta.Metadata,
		attrs:       objectACLAttrs(attrs, r.URL.Query().Get("predefinedAcl"), meta.ACL),
		pre:         parsePrecondition(r.URL.Query()),
	}
	h.resumableMu.Unlock()

	location := selfLink(r, r.URL.Path) + "?uploadType=resumable&upload_id=" + url.QueryEscape(sessionID)
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusOK)
}

// readResumableInitMetadata parses the optional JSON object metadata carried in
// the resumable init POST body. A missing or unparseable body yields a zero
// value (name/content-type then come from the query and upload headers).
func (*Handler) readResumableInitMetadata(r *http.Request) uploadMetadata {
	if r.Body == nil {
		return uploadMetadata{}
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxPutBodyBytes))
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return uploadMetadata{}
	}

	var meta uploadMetadata
	if uErr := json.Unmarshal(raw, &meta); uErr != nil {
		return uploadMetadata{}
	}

	return meta
}

// uploadResumableChunk appends one Content-Range chunk to its session's buffer.
// Until the final chunk it replies 308 Resume Incomplete with a Range header; on
// the final chunk it commits the assembled object through the normal write path
// and replies 200 with the object resource.
func (h *Handler) uploadResumableChunk(w http.ResponseWriter, r *http.Request, sessionID string) {
	if sessionID == "" {
		writeError(w, http.StatusBadRequest, "invalid", "upload_id required")
		return
	}

	h.resumableMu.Lock()
	sess := h.resumable[sessionID]
	h.resumableMu.Unlock()

	if sess == nil {
		writeError(w, http.StatusNotFound, "notFound", "resumable upload session not found")
		return
	}

	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPutBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "could not read chunk body")
		return
	}

	contentRange := r.Header.Get("Content-Range")

	start, total, problem := chunkRange(contentRange, int64(len(data)))
	if problem != "" {
		writeError(w, http.StatusBadRequest, "invalid", problem)
		return
	}

	buffered, contiguous := sess.appendChunk(start, data)

	if total != rangeTotalUnknown && buffered > total {
		writeError(w, http.StatusBadRequest, "invalid", fmt.Sprintf(
			"Invalid request. The upload already holds %d byte(s), more than Content-Range %q declares.", buffered, contentRange))

		return
	}

	// The upload commits only once the buffer holds the full declared size and no
	// gap was left behind. Gating finality on a chunk claiming the last byte would
	// wrongly commit a short object when that chunk arrives after a gap.
	if !contiguous || total == rangeTotalUnknown || buffered < total {
		writeResumeIncomplete(w, r, buffered)
		return
	}

	h.commitResumable(w, r, sessionID, sess)
}

// chunkRange reads a chunk's Content-Range and checks it against the size of the
// request body: ranges are inclusive, and "bytes */total" carries no bytes. A
// non-empty problem is the message for the 400 answer.
func chunkRange(header string, size int64) (start, total int64, problem string) {
	start, end, total, ok := parseContentRange(header)
	if !ok {
		return 0, 0, fmt.Sprintf("malformed Content-Range %q", header)
	}

	if want := end - start + 1; size != want {
		return 0, 0, fmt.Sprintf("Invalid request. There were %d byte(s) in the request body. "+
			"There should have been %d byte(s) according to the Content-Range header %q.", size, want, header)
	}

	return start, total, ""
}

// appendChunk appends a contiguous chunk's bytes and reports the resulting
// buffered length. contiguous is false when a bytes-carrying chunk begins past
// the current buffer length (a gap). Nothing is appended in that case. A
// status-probe (no bytes) or an already-buffered replay no-ops but stays
// contiguous.
func (s *resumableSession) appendChunk(start int64, data []byte) (buffered int64, contiguous bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(data) > 0 && start > int64(len(s.buf)) {
		return int64(len(s.buf)), false
	}

	if len(data) > 0 && start == int64(len(s.buf)) {
		s.buf = append(s.buf, data...)
	}

	return int64(len(s.buf)), true
}

// writeResumeIncomplete signals the client that the bytes so far are stored and
// more chunks are expected. The Go SDK sets "X-GUploader-No-308: yes" asking the
// server to convey this as a 200 carrying an "X-Http-Status-Code-Override: 308"
// header (some HTTP stacks mishandle a bare 308); otherwise a real 308 is sent.
func writeResumeIncomplete(w http.ResponseWriter, r *http.Request, buffered int64) {
	// No Range header means nothing has been stored yet.
	if buffered > 0 {
		w.Header().Set("Range", "bytes=0-"+strconv.FormatInt(buffered-1, 10))
	}

	if strings.EqualFold(r.Header.Get("X-Guploader-No-308"), "yes") {
		w.Header().Set("X-Http-Status-Code-Override", "308")
		w.WriteHeader(http.StatusOK)

		return
	}

	w.WriteHeader(statusResumeIncomplete)
}

// commitResumable writes the fully-assembled session buffer through the normal
// object-write path and drops the session.
func (h *Handler) commitResumable(w http.ResponseWriter, r *http.Request, sessionID string, sess *resumableSession) {
	h.resumableMu.Lock()
	delete(h.resumable, sessionID)
	h.resumableMu.Unlock()

	sess.mu.Lock()
	data := sess.buf
	sess.mu.Unlock()

	attrs := *sess.attrs
	withDeclaredHashes(r, &attrs)

	h.storeObject(w, r, sess.bucket, sess.name, sess.contentType, data, sess.metadata, &attrs, sess.pre)
}

// parseContentRange parses a resumable-upload Content-Range: "bytes start-end/
// total", "bytes start-end/*" (total unknown), or "bytes */total" (a size probe
// with no bytes). total is rangeTotalUnknown for "*"; end is -1 when the range
// numerator is "*". ok is false on a malformed header, including a range that
// ends past the total.
func parseContentRange(header string) (start, end, total int64, ok bool) {
	const prefix = "bytes "

	if !strings.HasPrefix(header, prefix) {
		return 0, 0, 0, false
	}

	spec := strings.TrimPrefix(header, prefix)

	slash := strings.IndexByte(spec, '/')
	if slash < 0 {
		return 0, 0, 0, false
	}

	rangePart, totalPart := spec[:slash], spec[slash+1:]

	total = rangeTotalUnknown
	if totalPart != "*" {
		total, ok = parseNonNegInt64(totalPart)
		if !ok {
			return 0, 0, 0, false
		}
	}

	if rangePart == "*" {
		return 0, rangeTotalUnknown, total, true
	}

	start, end, ok = parseByteSpan(rangePart)
	if !ok || (total != rangeTotalUnknown && end >= total) {
		return 0, 0, 0, false
	}

	return start, end, total, true
}

// parseByteSpan parses the "start-end" part of a Content-Range.
func parseByteSpan(span string) (start, end int64, ok bool) {
	first, last, found := strings.Cut(span, "-")
	if !found {
		return 0, 0, false
	}

	start, ok = parseNonNegInt64(first)
	if !ok {
		return 0, 0, false
	}

	end, ok = parseNonNegInt64(last)
	if !ok || end < start {
		return 0, 0, false
	}

	return start, end, true
}

func parseNonNegInt64(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}

	return n, true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}

	return ""
}

// parsePrecondition extracts the GCS write preconditions from the request query
// (ifGenerationMatch/ifGenerationNotMatch/ifMetagenerationMatch/
// ifMetagenerationNotMatch). Each is a nil pointer when absent.
func parsePrecondition(q url.Values) storagedriver.GCSPrecondition {
	return storagedriver.GCSPrecondition{
		IfGenerationMatch:        parseInt64Ptr(q.Get("ifGenerationMatch")),
		IfGenerationNotMatch:     parseInt64Ptr(q.Get("ifGenerationNotMatch")),
		IfMetagenerationMatch:    parseInt64Ptr(q.Get("ifMetagenerationMatch")),
		IfMetagenerationNotMatch: parseInt64Ptr(q.Get("ifMetagenerationNotMatch")),
	}
}

func parseInt64Ptr(s string) *int64 {
	if s == "" {
		return nil
	}

	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}

	return &n
}

// readPrecondition extracts the conditional-read preconditions. The Go client
// sends them on the JSON metadata request as query params but on the media
// download as x-goog-if-* headers, so both are consulted (query wins).
func readPrecondition(r *http.Request) storagedriver.GCSPrecondition {
	q := r.URL.Query()
	h := r.Header

	return storagedriver.GCSPrecondition{
		IfGenerationMatch:        firstInt64Ptr(q.Get("ifGenerationMatch"), h.Get("X-Goog-If-Generation-Match")),
		IfGenerationNotMatch:     firstInt64Ptr(q.Get("ifGenerationNotMatch"), h.Get("X-Goog-If-Generation-Not-Match")),
		IfMetagenerationMatch:    firstInt64Ptr(q.Get("ifMetagenerationMatch"), h.Get("X-Goog-If-Metageneration-Match")),
		IfMetagenerationNotMatch: firstInt64Ptr(q.Get("ifMetagenerationNotMatch"), h.Get("X-Goog-If-Metageneration-Not-Match")),
	}
}

// firstInt64Ptr returns the first parseable int64 pointer among its args.
func firstInt64Ptr(vals ...string) *int64 {
	for _, v := range vals {
		if p := parseInt64Ptr(v); p != nil {
			return p
		}
	}

	return nil
}

// parseGeneration extracts the ?generation object-revision selector; nil (and a
// meaningless generation=0) select the live object.
func parseGeneration(q url.Values) *int64 {
	g := parseInt64Ptr(q.Get("generation"))
	if g != nil && *g == 0 {
		return nil
	}

	return g
}

// evalReadPrecondition evaluates the conditional-read preconditions against the
// object being returned. It reports the HTTP status the response must be
// short-circuited with (412 for a failed Match, 304 for a satisfied NotMatch)
// and false when the read should proceed. This mirrors real GCS's conditional
// GET semantics.
func evalReadPrecondition(pre storagedriver.GCSPrecondition, gen, metagen int64) (int, bool) {
	if pre.IfGenerationMatch != nil && gen != *pre.IfGenerationMatch {
		return http.StatusPreconditionFailed, true
	}

	if pre.IfMetagenerationMatch != nil && metagen != *pre.IfMetagenerationMatch {
		return http.StatusPreconditionFailed, true
	}

	if pre.IfGenerationNotMatch != nil && gen == *pre.IfGenerationNotMatch {
		return http.StatusNotModified, true
	}

	if pre.IfMetagenerationNotMatch != nil && metagen == *pre.IfMetagenerationNotMatch {
		return http.StatusNotModified, true
	}

	return 0, false
}

// writeConditionalRead writes the short-circuit response for a conditional read:
// a 304 carries no body, a 412 the conditionNotMet error envelope.
func writeConditionalRead(w http.ResponseWriter, status int) {
	if status == http.StatusNotModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	writeError(w, http.StatusPreconditionFailed, "conditionNotMet", "conditionNotMet")
}

// writePreconditionOrErr maps a *GCSPreconditionError to a 412 conditionNotMet
// response, an *invalidParameterError to a 400 invalidParameter one and any
// other error through writeErr.
func writePreconditionOrErr(w http.ResponseWriter, err error) {
	var preErr *storagedriver.GCSPreconditionError
	if errors.As(err, &preErr) {
		writeError(w, http.StatusPreconditionFailed, "conditionNotMet", preErr.Error())
		return
	}

	var paramErr *invalidParameterError
	if errors.As(err, &paramErr) {
		writeError(w, http.StatusBadRequest, reasonInvalidParameter, paramErr.Error())
		return
	}

	var immErr *storagedriver.GCSImmutableError
	if errors.As(err, &immErr) {
		reason := immErr.Reason
		if reason == "" {
			reason = "retentionPolicyNotMet"
		}

		writeError(w, http.StatusForbidden, reason, immErr.Error())

		return
	}

	writeErr(w, err)
}

// storeObject writes an object through the preconditioned GCS path when the
// backing driver supports it (returning a 412 on a failed precondition), else
// falls back to the plain Bucket.PutObject.
func (h *Handler) storeObject(
	w http.ResponseWriter, r *http.Request, bucket, name, contentType string,
	data []byte, metadata map[string]string, attrs *storagedriver.GCSObjectAttrs, pre storagedriver.GCSPrecondition,
) {
	var (
		info *storagedriver.ObjectInfo
		err  error
	)

	prev, replaced := h.objectResourceForEvent(r, bucket, name, nil)

	if h.ext != nil {
		info, err = h.ext.PutObjectGCS(r.Context(), bucket, name, data, contentType, metadata, attrs, pre)
		if err != nil {
			writePreconditionOrErr(w, err)
			return
		}
	} else {
		if putErr := h.bucket.PutObject(r.Context(), bucket, name, data, contentType, metadata); putErr != nil {
			writeErr(w, putErr)
			return
		}

		if info, err = h.bucket.HeadObject(r.Context(), bucket, name); err != nil {
			writeErr(w, err)
			return
		}
	}

	resource := toObjectResource(info, bucket, r)
	h.withObjectACL(r, &resource)
	showHashes(&resource, info)
	writeResource(w, r, resource)

	h.emitWritten(r, bucket, &resource, &prev, replaced)
}

func (h *Handler) uploadMedia(w http.ResponseWriter, r *http.Request, bucket, name string) {
	if name == "" {
		writeError(w, http.StatusBadRequest, "invalid", "name query parameter required")
		return
	}

	limited := http.MaxBytesReader(w, r.Body, maxPutBodyBytes)

	data, err := io.ReadAll(limited)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "could not read body")
		return
	}

	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		contentType = contentTypeBinary
	}

	attrs := &storagedriver.GCSObjectAttrs{}
	if err := withCustomerKey(r, attrs); err != nil {
		writeErr(w, err)
		return
	}

	withDeclaredHashes(r, attrs)

	h.storeObject(w, r, bucket, name, contentType, data, nil,
		objectACLAttrs(attrs, r.URL.Query().Get("predefinedAcl"), nil), parsePrecondition(r.URL.Query()))
}

// uploadMultipart parses a multipart/related body where the first part is a
// JSON metadata object and the second part is the binary payload.
func (h *Handler) uploadMultipart(w http.ResponseWriter, r *http.Request, bucket string) {
	contentType := r.Header.Get("Content-Type")

	boundary := extractBoundary(contentType)
	if boundary == "" {
		writeError(w, http.StatusBadRequest, "invalid", "missing multipart boundary")
		return
	}

	limited := http.MaxBytesReader(w, r.Body, maxPutBodyBytes)

	raw, err := io.ReadAll(limited)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "could not read body")
		return
	}

	meta, payload, payloadCT, ok := parseMultipart(raw, boundary)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid", "malformed multipart body")
		return
	}

	// The object name may come from the metadata part or the `name` query
	// parameter; per the GCS Objects: insert contract the query parameter
	// "Overrides the object metadata's name value, if any" and is "Not required
	// if the request body contains object metadata that includes a name value".
	// The Terraform google provider and gcloud/gsutil put the name in the query
	// string and omit it from the metadata part, so consulting only the metadata
	// name (as before) rejected every such upload.
	name := firstNonEmpty(r.URL.Query().Get("name"), meta.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "invalid", "Required parameter: name")
		return
	}

	if payloadCT == "" {
		payloadCT = contentTypeBinary
	}

	attrs := uploadAttrs(&meta)
	if err := withCustomerKey(r, attrs); err != nil {
		writeErr(w, err)
		return
	}

	withDeclaredHashes(r, attrs)

	h.storeObject(w, r, bucket, name, payloadCT, payload, meta.Metadata,
		objectACLAttrs(attrs, r.URL.Query().Get("predefinedAcl"), meta.ACL), parsePrecondition(r.URL.Query()))
}

func (h *Handler) listObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	q := r.URL.Query()

	maxResults, err := pageSize(q, defaultMaxObjects)
	if err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	opts := storagedriver.ListOptions{
		Prefix:    q.Get("prefix"),
		Delimiter: q.Get("delimiter"),
		MaxKeys:   maxResults,
		PageToken: q.Get("pageToken"),

		StartOffset:              q.Get("startOffset"),
		EndOffset:                q.Get("endOffset"),
		MatchGlob:                q.Get("matchGlob"),
		IncludeTrailingDelimiter: queryBool(q, "includeTrailingDelimiter"),
	}

	if queryBool(q, "softDeleted") {
		h.listSoftDeleted(w, r, bucket, &opts)
		return
	}

	// versions=true lists every generation (current + archived), not just the
	// live objects. Real GCS retains prior generations on a versioned bucket.
	listFn := h.bucket.ListObjects
	if queryBool(q, "versions") && h.ext != nil {
		listFn = h.ext.ListObjectGenerations
	}

	result, err := listFn(r.Context(), bucket, opts)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := objectsListResponse{
		Kind:          kindObjects,
		Prefixes:      result.CommonPrefixes,
		NextPageToken: result.NextPageToken,
	}

	for i := range result.Objects {
		item := toObjectResourceFromInfo(&result.Objects[i], bucket, r)
		h.withObjectACL(r, &item)
		out.Items = append(out.Items, item)
	}

	writeResource(w, r, out)
}

func (h *Handler) objectOp(w http.ResponseWriter, r *http.Request, bucket, objAndRest string) {
	// Detect rewriteTo / copyTo / compose sub-resources, e.g.
	// "k1/rewriteTo/b/dstb/o/dstk" or "dst/compose".
	if object, entity, ok := objectACLRoute(r, objAndRest); ok {
		h.serveObjectACL(w, r, bucket, object, entity)
		return
	}

	if verb, ok := objectVerbRoute(r); ok {
		h.serveObjectVerb(w, r, bucket, verb)
		return
	}

	if r.Method == http.MethodGet && queryBool(r.URL.Query(), "softDeleted") {
		h.getSoftDeleted(w, r, bucket, objAndRest)
		return
	}

	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("alt") == altMedia {
			h.downloadObject(w, r, bucket, objAndRest)
			return
		}

		h.getObjectMetadata(w, r, bucket, objAndRest)
	case http.MethodPatch, http.MethodPut:
		h.updateObject(w, r, bucket, objAndRest)
	case http.MethodDelete:
		h.deleteObject(w, r, bucket, objAndRest)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// serveObjectVerb dispatches compose, restore, rewriteTo and copyTo.
func (h *Handler) serveObjectVerb(w http.ResponseWriter, r *http.Request, bucket string, verb objectVerb) {
	switch verb.name {
	case verbCompose:
		h.composeObject(w, r, bucket, verb.object)
	case verbRestore:
		h.restoreObject(w, r, bucket, verb.object)
	default:
		h.copyObject(w, r, bucket, verb.object, verb.tail, verb.name == verbRewriteTo)
	}
}

// updateObject handles PATCH/PUT /b/{bucket}/o/{obj}, an Objects: patch/update
// that mutates system properties and/or custom metadata without touching data.
func (h *Handler) updateObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	if h.ext == nil {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "object update not supported")
		return
	}

	var body objectPatchBody
	if !decodeJSON(w, r, &body) {
		return
	}

	upd := storagedriver.GCSObjectUpdate{
		ContentType:        body.ContentType,
		CacheControl:       body.CacheControl,
		ContentEncoding:    body.ContentEncoding,
		ContentDisposition: body.ContentDisposition,
		ContentLanguage:    body.ContentLanguage,
		Metadata:           body.Metadata,
		TemporaryHold:      body.TemporaryHold,
		EventBasedHold:     body.EventBasedHold,
		Replace:            r.Method == http.MethodPut,
	}

	if err := withRetentionPatch(&upd, body.Retention, queryBool(r.URL.Query(), "overrideUnlockedRetention")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}

	info, err := h.ext.UpdateObjectGCS(r.Context(), bucket, key, upd, parsePrecondition(r.URL.Query()))
	if err != nil {
		writePreconditionOrErr(w, err)
		return
	}

	t := aclTarget{bucket: bucket, scope: aclScopeObject, object: key}
	if aclErr := h.applyACLRequest(r.Context(), t, r.URL.Query().Get("predefinedAcl"), body.ACL); aclErr != nil {
		writeErr(w, aclErr)
		return
	}

	resource := toObjectResource(info, bucket, r)
	h.withObjectACL(r, &resource)
	writeResource(w, r, resource)
	h.emitObjectEvent(r, bucket, &resource, eventTypeObjectMetadataUpdate, nil)
}

func (h *Handler) getObjectMetadata(w http.ResponseWriter, r *http.Request, bucket, key string) {
	q := r.URL.Query()

	info, err := h.headObject(r, bucket, key, parseGeneration(q))
	if err != nil {
		writeErr(w, err)
		return
	}

	if status, short := evalReadPrecondition(readPrecondition(r), info.Generation, info.Metageneration); short {
		writeConditionalRead(w, status)
		return
	}

	resource := toObjectResource(info, bucket, r)
	h.withObjectACL(r, &resource)

	// The key is optional on a metadata read; with the right one the hashes show.
	if key := customerKeySHA(r); key != "" {
		if err := h.verifyKey(info.CustomerKeySHA256, key); err != nil {
			writeErr(w, err)
			return
		}

		showHashes(&resource, info)
	}

	writeResource(w, r, resource)
}

func (h *Handler) downloadObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	q := r.URL.Query()

	obj, err := h.fetchObject(r, bucket, key, parseGeneration(q))
	if err != nil {
		writeErr(w, err)
		return
	}

	if status, short := evalReadPrecondition(readPrecondition(r), obj.Info.Generation, obj.Info.Metageneration); short {
		writeConditionalRead(w, status)
		return
	}

	if err := h.verifyKey(obj.Info.CustomerKeySHA256, customerKeySHA(r)); err != nil {
		writeErr(w, err)
		return
	}

	// Decompression comes first: GCS ignores a Range header when it transcodes.
	if servesDecompressed(r, &obj.Info) && writeDecompressed(w, obj) {
		return
	}

	if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
		h.writeRangedObject(w, obj, rangeHeader)
		return
	}

	w.Header().Set("Content-Type", obj.Info.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(obj.Data)), 10))
	setObjectHeaders(w, &obj.Info)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(obj.Data) //nolint:gosec // raw object bytes
}

// setObjectHeaders writes the object headers real GCS sends on a download or
// HEAD: etag, the x-goog-hash digests, generation, metageneration, the stored
// (pre-decompression) length and content encoding, the last modification and
// the system properties the object was stored with.
func setObjectHeaders(w http.ResponseWriter, info *storagedriver.ObjectInfo) {
	h := w.Header()
	h.Set("ETag", info.ETag)

	var hashes []string
	if info.CRC32C != "" {
		hashes = append(hashes, "crc32c="+info.CRC32C)
	}

	if info.MD5 != "" {
		hashes = append(hashes, "md5="+info.MD5)
	}

	if len(hashes) > 0 {
		h.Set("X-Goog-Hash", strings.Join(hashes, ","))
	}

	h.Set("X-Goog-Generation", strconv.FormatInt(max(info.Generation, 1), 10))
	h.Set("X-Goog-Metageneration", strconv.FormatInt(max(info.Metageneration, 1), 10))
	h.Set("X-Goog-Stored-Content-Length", strconv.FormatInt(info.Size, 10))

	encoding := info.ContentEncoding
	if encoding == "" {
		encoding = "identity"
	}

	h.Set("X-Goog-Stored-Content-Encoding", encoding)
	h.Set("Accept-Ranges", "bytes")

	if modified, err := time.Parse(time.RFC3339, info.LastModified); err == nil {
		h.Set("Last-Modified", modified.UTC().Format(http.TimeFormat))
	}

	for name, value := range map[string]string{
		"Cache-Control":       info.CacheControl,
		"Content-Disposition": info.ContentDisposition,
		"Content-Encoding":    info.ContentEncoding,
		"Content-Language":    info.ContentLanguage,
	} {
		if value != "" {
			h.Set(name, value)
		}
	}
}

// writeRangedObject serves an alt=media download carrying a Range header: 206
// with a Content-Range slice when satisfiable, 416 when out of bounds, and a
// full 200 body when the header is unparseable, matching real GCS.
func (*Handler) writeRangedObject(w http.ResponseWriter, obj *storagedriver.Object, header string) {
	total := int64(len(obj.Data))
	start, end, outcome := parseByteRange(header, total)

	switch outcome {
	case rangeUnsatisfiable:
		w.Header().Set("Content-Range", "bytes */"+strconv.FormatInt(total, 10))
		writeError(w, http.StatusRequestedRangeNotSatisfiable, "requestedRangeNotSatisfiable",
			"the requested range is not satisfiable")
	case rangeOK:
		w.Header().Set("Content-Type", obj.Info.ContentType)
		w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
		setObjectHeaders(w, &obj.Info)
		w.Header().Set("Content-Range", "bytes "+strconv.FormatInt(start, 10)+"-"+
			strconv.FormatInt(end, 10)+"/"+strconv.FormatInt(total, 10))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(obj.Data[start : end+1]) //nolint:gosec // bounded slice of object bytes
	case rangeIgnore:
		w.Header().Set("Content-Type", obj.Info.ContentType)
		w.Header().Set("Content-Length", strconv.FormatInt(total, 10))
		setObjectHeaders(w, &obj.Info)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(obj.Data) //nolint:gosec // raw object bytes
	}
}

// rangeOutcome classifies a Range header against an object.
type rangeOutcome int

const (
	rangeIgnore        rangeOutcome = iota // unparseable header → serve full body (200)
	rangeUnsatisfiable                     // valid syntax but out of bounds → 416
	rangeOK                                // satisfiable → 206
)

// parseByteRange parses a single HTTP byte range ("bytes=0-4", "bytes=5-",
// "bytes=-5") against an object of size total, returning the inclusive
// [start,end] offsets and an outcome. Only the first range of a multi-range
// header is honored (the common single-range download path).
func parseByteRange(header string, total int64) (start, end int64, outcome rangeOutcome) {
	const prefix = "bytes="
	if !strings.HasPrefix(header, prefix) {
		return 0, 0, rangeIgnore
	}

	spec := strings.TrimPrefix(header, prefix)
	if idx := strings.IndexByte(spec, ','); idx >= 0 {
		spec = spec[:idx]
	}

	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return 0, 0, rangeIgnore
	}

	startStr, endStr := spec[:dash], spec[dash+1:]

	if startStr == "" {
		return suffixRange(endStr, total)
	}

	return boundedRange(startStr, endStr, total)
}

// suffixRange handles "bytes=-N": the last N bytes of the object.
func suffixRange(endStr string, total int64) (start, end int64, outcome rangeOutcome) {
	n, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil {
		return 0, 0, rangeIgnore
	}

	if n <= 0 || total == 0 {
		return 0, 0, rangeUnsatisfiable
	}

	if n > total {
		n = total
	}

	return total - n, total - 1, rangeOK
}

// boundedRange handles "bytes=start-" and "bytes=start-end".
func boundedRange(startStr, endStr string, total int64) (start, end int64, outcome rangeOutcome) {
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil {
		return 0, 0, rangeIgnore
	}

	if start >= total {
		return 0, 0, rangeUnsatisfiable
	}

	end = total - 1

	if endStr != "" {
		end, err = strconv.ParseInt(endStr, 10, 64)
		if err != nil || start > end {
			return 0, 0, rangeIgnore
		}

		if end >= total {
			end = total - 1
		}
	}

	return start, end, rangeOK
}

// headObject fetches an object's metadata, addressing a specific generation
// through the GCS extension when available.
func (h *Handler) headObject(r *http.Request, bucket, key string, gen *int64) (*storagedriver.ObjectInfo, error) {
	if h.ext != nil {
		return h.ext.HeadObjectGCS(r.Context(), bucket, key, gen)
	}

	return h.bucket.HeadObject(r.Context(), bucket, key)
}

// fetchObject fetches an object's bytes+metadata, addressing a specific
// generation through the GCS extension when available.
func (h *Handler) fetchObject(r *http.Request, bucket, key string, gen *int64) (*storagedriver.Object, error) {
	if h.ext != nil {
		return h.ext.GetObjectGCS(r.Context(), bucket, key, gen)
	}

	return h.bucket.GetObject(r.Context(), bucket, key)
}

func (h *Handler) deleteObject(w http.ResponseWriter, r *http.Request, bucket, key string) {
	q := r.URL.Query()
	gen := parseGeneration(q)

	// Capture the object resource for the OBJECT_DELETE event before it is
	// removed (best-effort: skip the event when it can't be read).
	deletedRes, haveRes := h.objectResourceForEvent(r, bucket, key, gen)

	if h.ext != nil {
		if err := h.ext.DeleteObjectGCS(r.Context(), bucket, key, gen, parsePrecondition(q)); err != nil {
			writePreconditionOrErr(w, err)
			return
		}
	} else if err := h.bucket.DeleteObject(r.Context(), bucket, key); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)

	if !haveRes {
		return
	}

	event := eventTypeObjectDelete
	if gen == nil && h.versioningEnabled(r.Context(), bucket) {
		event = eventTypeObjectArchive
	}

	h.emitObjectEvent(r, bucket, &deletedRes, event, nil)
}

// objectResourceForEvent reads the object's current metadata as an
// objectResource for a notification event, returning ok=false when it can't be
// read (a missing object or a driver without head support).
func (h *Handler) objectResourceForEvent(r *http.Request, bucket, key string, gen *int64) (objectResource, bool) {
	info, err := h.headObject(r, bucket, key, gen)
	if err != nil || info == nil {
		return objectResource{}, false
	}

	return toObjectResource(info, bucket, r), true
}

// directMedia handles direct /{bucket}/{object} URLs for media download.
func (h *Handler) directMedia(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/")

	parts := strings.SplitN(rest, "/", pathBucketAndKey)

	if len(parts) != pathBucketAndKey {
		writeError(w, http.StatusNotFound, "notFound", "malformed media path")
		return
	}

	bucket, key := parts[0], parts[1]

	switch r.Method {
	case http.MethodOptions:
		h.corsPreflight(w, r, bucket)
	case http.MethodGet:
		h.downloadObject(w, r, bucket, key)
	case http.MethodHead:
		h.headMedia(w, r, bucket, key)
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
	}
}

// headMedia answers HEAD /{bucket}/{object} with the headers of the matching
// GET: the same ?generation selector and read preconditions apply.
func (h *Handler) headMedia(w http.ResponseWriter, r *http.Request, bucket, key string) {
	info, err := h.headObject(r, bucket, key, parseGeneration(r.URL.Query()))
	if err != nil {
		writeErr(w, err)
		return
	}

	if status, short := evalReadPrecondition(readPrecondition(r), info.Generation, info.Metageneration); short {
		writeConditionalRead(w, status)
		return
	}

	if err := h.hideHashesWithoutKey(r, info); err != nil {
		writeErr(w, err)
		return
	}

	if servesDecompressed(r, info) {
		setDecompressedHeaders(w, info)
		w.WriteHeader(http.StatusOK)

		return
	}

	w.Header().Set("Content-Type", info.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	setObjectHeaders(w, info)
	w.WriteHeader(http.StatusOK)
}

func toObjectResource(info *storagedriver.ObjectInfo, bucket string, r *http.Request) objectResource {
	generation := info.Generation
	if generation == 0 {
		generation = 1
	}

	metageneration := info.Metageneration
	if metageneration == 0 {
		metageneration = 1
	}

	genStr := strconv.FormatInt(generation, 10)

	storageClass := info.StorageClass
	if storageClass == "" {
		storageClass = defaultStorageClass
	}

	// timeCreated is fixed at first write; updated advances on overwrite or a
	// metadata patch. Providers that don't track a distinct creation time leave
	// Created empty, so fall back to LastModified.
	created := info.Created
	if created == "" {
		created = info.LastModified
	}

	objectPath := "b/" + bucket + "/o/" + escapeObjectName(info.Key)

	res := objectResource{
		Kind:                    "storage#object",
		ID:                      bucket + "/" + info.Key + "/" + genStr,
		Name:                    info.Key,
		Bucket:                  bucket,
		Generation:              genStr,
		Metageneration:          strconv.FormatInt(metageneration, 10),
		ContentType:             info.ContentType,
		Size:                    strconv.FormatInt(info.Size, 10),
		MD5Hash:                 info.MD5,
		CRC32C:                  info.CRC32C,
		ETag:                    info.ETag,
		StorageClass:            storageClass,
		CacheControl:            info.CacheControl,
		ContentEncoding:         info.ContentEncoding,
		ContentDisposition:      info.ContentDisposition,
		ContentLanguage:         info.ContentLanguage,
		TimeCreated:             created,
		Updated:                 info.LastModified,
		TimeDeleted:             info.Deleted,
		Metadata:                info.Metadata,
		TemporaryHold:           info.TemporaryHold,
		EventBasedHold:          info.EventBasedHold,
		RetentionExpirationTime: info.RetentionExpiration,
		SelfLink:                selfLink(r, jsonAPIPrefix+objectPath),
		MediaLink:               selfLink(r, downloadAPIPrefix+objectPath+"?generation="+genStr+"&alt=media"),
		ComponentCount:          info.ComponentCount,
		SoftDeleteTime:          info.SoftDeleteTime,
		HardDeleteTime:          info.HardDeleteTime,
	}

	if info.RetentionMode != "" {
		res.Retention = &retentionConfig{Mode: info.RetentionMode, RetainUntilTime: info.RetainUntilTime}
	}

	// Hashes of a customer-encrypted object are only shown to a request that
	// carries the key (showHashes).
	if info.CustomerKeySHA256 != "" {
		res.CustomerEncryption = &customerEncryption{EncryptionAlgorithm: encryptionAES256, KeySha256: info.CustomerKeySHA256}
		res.MD5Hash, res.CRC32C = "", ""
	}

	return res
}

func toObjectResourceFromInfo(info *storagedriver.ObjectInfo, bucket string, r *http.Request) objectResource {
	return toObjectResource(info, bucket, r)
}

// escapeObjectName percent-encodes an object name as one URL path segment. GCS
// wants more characters encoded there than url.PathEscape does ("$&+=:@"), and
// a space as %20.
func escapeObjectName(name string) string {
	return strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
}

func selfLink(r *http.Request, suffix string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host + suffix
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxPutBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return false
	}

	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, reason, msg string) {
	gcprest.NoteError(w, reason, msg)
	writeJSON(w, status, errorEnvelope{
		Error: errorBody{
			Code:    status,
			Message: msg,
			Status:  reason,
			Errors: []errorDetail{{
				Domain:  "global",
				Reason:  reason,
				Message: msg,
			}},
		},
	})
}

func writeErr(w http.ResponseWriter, err error) {
	var apiErr *storagedriver.GCSAPIError
	if errors.As(err, &apiErr) {
		writeError(w, apiErr.Status, apiErr.Reason, apiErr.Message)
		return
	}

	msg := cerrors.Message(err)

	var badKey *storagedriver.GCSBadKMSKeyError
	if errors.As(err, &badKey) {
		writeError(w, http.StatusBadRequest, "cloudKmsBadKey", msg)
		return
	}

	var badParam *storagedriver.GCSInvalidParameterError
	if errors.As(err, &badParam) {
		writeError(w, http.StatusBadRequest, reasonInvalidParameter, msg)
		return
	}

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "notFound", msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "conflict", msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "invalid", msg)
	case cerrors.IsFailedPrecondition(err):
		// Real GCS refuses to delete a non-empty bucket with 409 conflict,
		// not a 5xx (which would trigger client retry backoff).
		writeError(w, http.StatusConflict, "conflict", msg)
	default:
		writeError(w, http.StatusInternalServerError, "internalError", msg)
	}
}

// extractBoundary pulls the boundary= directive out of a Content-Type header.
// RFC 2046 allows the value to be a quoted-string: the SDKs send "..." or
// nothing, while gcloud (Python email formatting) single-quotes it as '...'
// (issue #1817). Only a matched quote pair is removed, so an unbalanced quote
// stays a boundary mismatch instead of being trimmed into a working boundary.
func extractBoundary(ct string) string {
	for _, part := range strings.Split(ct, ";") {
		part = strings.TrimSpace(part)

		boundary, ok := strings.CutPrefix(part, "boundary=")
		if !ok {
			continue
		}

		boundary = strings.TrimSpace(boundary)
		if len(boundary) >= 2 && (boundary[0] == '"' || boundary[0] == '\'') &&
			boundary[len(boundary)-1] == boundary[0] {
			boundary = boundary[1 : len(boundary)-1]
		}

		return boundary
	}

	return ""
}

// uploadMetadata is the JSON metadata part of a multipart upload.
type uploadMetadata struct {
	Name               string            `json:"name"`
	ContentType        string            `json:"contentType,omitempty"`
	CacheControl       string            `json:"cacheControl,omitempty"`
	ContentEncoding    string            `json:"contentEncoding,omitempty"`
	ContentDisposition string            `json:"contentDisposition,omitempty"`
	ContentLanguage    string            `json:"contentLanguage,omitempty"`
	StorageClass       string            `json:"storageClass,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	ACL                []aclResource     `json:"acl,omitempty"`
	MD5Hash            string            `json:"md5Hash,omitempty"`
	CRC32C             string            `json:"crc32c,omitempty"`
	Retention          *retentionConfig  `json:"retention,omitempty"`
	TemporaryHold      bool              `json:"temporaryHold,omitempty"`
	EventBasedHold     *bool             `json:"eventBasedHold,omitempty"`
}

// parseMultipart extracts metadata, payload, and payload content-type from a
// multipart/related body. ok=false if either part is missing. The payload is
// framed by RFC 2046 boundary delimiters ("\r\n--boundary"); using the stdlib
// reader keeps the payload byte-exact even when it ends in '-', '\r', or '\n'.
func parseMultipart(raw []byte, boundary string) (
	meta uploadMetadata, payload []byte, payloadContentType string, ok bool,
) {
	mr := multipart.NewReader(bytes.NewReader(raw), boundary)

	// First part: JSON object metadata.
	metaPart, err := mr.NextRawPart()
	if err != nil {
		return uploadMetadata{}, nil, "", false
	}

	metaBody, err := io.ReadAll(metaPart)
	if err != nil {
		return uploadMetadata{}, nil, "", false
	}

	if err := json.Unmarshal(bytes.TrimSpace(metaBody), &meta); err != nil {
		return uploadMetadata{}, nil, "", false
	}

	// Second part: raw object payload.
	payloadPart, err := mr.NextRawPart()
	if err != nil {
		return uploadMetadata{}, nil, "", false
	}

	payload, err = io.ReadAll(payloadPart)
	if err != nil {
		return uploadMetadata{}, nil, "", false
	}

	// Real GCS gives metadata.contentType precedence over the media part's
	// Content-Type header (SDKs often send application/octet-stream there).
	payloadContentType = meta.ContentType
	if payloadContentType == "" {
		payloadContentType = payloadPart.Header.Get("Content-Type")
	}

	return meta, payload, payloadContentType, true
}

// writeResource writes a 200 JSON resource, honoring the `fields`
// partial-response query parameter.
func writeResource(w http.ResponseWriter, r *http.Request, v any) {
	raw, err := gcprest.FilterFields(v, r.URL.Query().Get("fields"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "Invalid field selection "+r.URL.Query().Get("fields"))
		return
	}

	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(raw, '\n')) //nolint:gosec // JSON-encoded API resource, not HTML
}
