package ecr

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
	crdriver "github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// This file is the ECR registry v2 data plane: the OCI distribution HTTP API
// (the Docker Registry HTTP API V2) that `docker login`, `docker push`,
// `docker pull`, crane, oras and buildx speak to <account>.dkr.ecr.<region>
// .amazonaws.com. It is a separate handler from the JSON control plane because
// it routes on method and path, not X-Amz-Target:
//
//	GET    /v2/                                  API version check
//	GET    /v2/<name>/tags/list                  tags, paginated by n and last
//	GET    /v2/<name>/manifests/<ref>            manifest (HEAD, PUT, DELETE too)
//	GET    /v2/<name>/blobs/<digest>             layer bytes (HEAD too)
//	POST   /v2/<name>/blobs/uploads/             start, monolithic or mount upload
//	PATCH  /v2/<name>/blobs/uploads/<id>         upload a chunk (GET, PUT, DELETE too)
//
// The emulator does not authenticate registry requests: without --enforce-auth
// every request is served, with or without the Basic credential
// GetAuthorizationToken issues. Under --enforce-auth the SigV4 gate rejects
// them with an OCI 401 (WriteAuthError), since docker sends Basic auth.

// Registry v2 header names and values.
const (
	headerAPIVersion    = "Docker-Distribution-Api-Version"
	apiVersionValue     = "registry/2.0"
	headerContentDigest = "Docker-Content-Digest"
	headerUploadUUID    = "Docker-Upload-Uuid"
	headerLocation      = "Location"
	headerRange         = "Range"
	headerContentRange  = "Content-Range"
	headerContentType   = "Content-Type"
	headerContentLength = "Content-Length"
	headerAccept        = "Accept"
	headerAuthenticate  = "WWW-Authenticate"
	headerLink          = "Link"
	headerETag          = "ETag"
	contentTypeJSON     = "application/json; charset=utf-8"
	contentTypeOctet    = "application/octet-stream"
	v2Root              = "/v2"
	v2Prefix            = "/v2/"
	manifestsMarker     = "/manifests/"
	blobsMarker         = "/blobs/"
	uploadsMarker       = "/blobs/uploads/"
	tagsListSuffix      = "/tags/list"
	referrersMarker     = "/referrers/"
	ecrServiceName      = "ecr.amazonaws.com"
)

// OCI distribution error codes (distribution-spec "Error Codes").
const (
	codeBlobUnknown         = "BLOB_UNKNOWN"
	codeBlobUploadInvalid   = "BLOB_UPLOAD_INVALID"
	codeBlobUploadUnknown   = "BLOB_UPLOAD_UNKNOWN"
	codeDigestInvalid       = "DIGEST_INVALID"
	codeManifestBlobUnknown = "MANIFEST_BLOB_UNKNOWN"
	codeManifestInvalid     = "MANIFEST_INVALID"
	codeManifestUnknown     = "MANIFEST_UNKNOWN"
	codeNameUnknown         = "NAME_UNKNOWN"
	codePaginationInvalid   = "PAGINATION_NUMBER_INVALID"
	codeSizeInvalid         = "SIZE_INVALID"
	codeTagInvalid          = "TAG_INVALID"
	codeUnauthorized        = "UNAUTHORIZED"
	codeDenied              = "DENIED"
	codeUnsupported         = "UNSUPPORTED"
	codeUnknown             = "UNKNOWN"
)

// ECR exception names the provider tags its registry errors with.
const (
	excRepositoryNotFound = "RepositoryNotFoundException"
	excImageNotFound      = "ImageNotFoundException"
	excImageAlreadyExists = "ImageAlreadyExistsException"
	excLayersNotFound     = "LayersNotFoundException"
	excUploadNotFound     = "UploadNotFoundException"
	excInvalidLayer       = "InvalidLayerException"
	excInvalidLayerPart   = "InvalidLayerPartException"
	excDigestMismatch     = "ImageDigestDoesNotMatchException"
)

var (
	// repoNamePattern is the repository name pattern from the ECR API
	// reference (the same one CreateRepository validates against): lowercase
	// path components separated by "/", each made of [a-z0-9] runs joined by
	// ".", "_", "__" or a run of "-".
	repoNamePattern = regexp.MustCompile(`^[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)*$`)

	// digestPattern is the only digest algorithm ECR accepts.
	digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

	// tagPattern is the OCI tag grammar.
	tagPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)

	// registryHostPattern matches the ECR registry endpoints: IPv4
	// <account>.dkr.ecr[-fips].<region>.amazonaws.com[.cn] and dual-stack
	// <account>.dkr-ecr[-fips].<region>.on.aws. Its first non-empty group is
	// the region.
	registryHostPattern = regexp.MustCompile(`^[0-9]{12}\.(?:dkr\.ecr(?:-fips)?\.([a-z0-9-]+)\.amazonaws\.com(?:\.cn)?` +
		`|dkr-ecr(?:-fips)?\.([a-z0-9-]+)\.on\.aws)$`)

	// starportBucketPattern matches ECR's managed layer S3 bucket name.
	starportBucketPattern = regexp.MustCompile(`^prod-([a-z0-9-]+)-starport-layer-bucket$`)
)

// registryBackend is the AWS-specific registry v2 surface of the ECR provider:
// blob storage, upload sessions, and a pull-free image lookup. It is not part
// of the portable ContainerRegistry driver (Azure ACR and GCP Artifact Registry
// model their data planes separately), so NewDataPlane type-asserts for it.
type registryBackend interface {
	crdriver.ContainerRegistry
	LookupImage(ctx context.Context, repository, reference string) (*crdriver.ImageDetail, error)
	StatBlob(ctx context.Context, repository, digest string) (int64, error)
	GetBlob(ctx context.Context, repository, digest string) ([]byte, error)
	PresignBlobDownload(ctx context.Context, registryID, repository, digest string) (path string, query url.Values, err error)
	GetSignedBlob(ctx context.Context, region, accountID, repository, digest string, query url.Values) ([]byte, error)
	MissingBlobs(ctx context.Context, repository string, digests []string) ([]string, error)
	MountBlob(ctx context.Context, repository, from, digest string) (int64, error)
	GetAccountSetting(ctx context.Context, name string) (settingName, settingValue string, err error)
	PutBlob(ctx context.Context, repository, digest string, data []byte) (int64, error)
	StartLayerUpload(ctx context.Context, repository string) (string, error)
	UploadLayerPart(ctx context.Context, repository, uploadID string, start int64, data []byte) (int64, error)
	LayerUploadStatus(ctx context.Context, repository, uploadID string) (int64, error)
	CancelLayerUpload(ctx context.Context, repository, uploadID string) error
	CompleteLayerUpload(ctx context.Context, repository, uploadID, digest string, data []byte) (int64, error)
}

// DataPlaneOption configures an ECR registry v2 DataPlane handler.
type DataPlaneOption func(*DataPlane)

// WithBlobRedirect controls whether GET /v2/<name>/blobs/<digest> answers
// with a 307 redirect to a presigned S3-style URL (true, the default matching
// real ECR) or serves the blob bytes directly with 200 OK (false).
func WithBlobRedirect(enabled bool) DataPlaneOption {
	return func(d *DataPlane) {
		d.blobRedirect = enabled
	}
}

// DataPlane serves the ECR registry v2 (OCI distribution) API and the
// presigned S3-style layer download URLs it redirects to.
type DataPlane struct {
	reg          registryBackend
	blobRedirect bool
}

// NewDataPlane returns the registry v2 handler for reg, and false when reg
// does not implement the registry v2 surface (a driver other than the AWS
// ECR provider), in which case no data plane should be registered.
func NewDataPlane(reg crdriver.ContainerRegistry, opts ...DataPlaneOption) (*DataPlane, bool) {
	backend, ok := reg.(registryBackend)
	if !ok {
		return nil, false
	}

	dp := &DataPlane{reg: backend, blobRedirect: true}

	for _, opt := range opts {
		if opt != nil {
			opt(dp)
		}
	}

	return dp, true
}

// RegistryHostRegion returns the region named by an ECR registry host
// (<account>.dkr.ecr.<region>.amazonaws.com or the dual-stack
// <account>.dkr-ecr.<region>.on.aws, with or without a port), or ""
// for any other host. docker sends no SigV4 credential scope, so this is the
// only place a registry v2 request names its region.
func RegistryHostRegion(host string) string {
	host = strings.ToLower(host)
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[i:], "]") {
		host = host[:i]
	}

	m := registryHostPattern.FindStringSubmatch(host)
	if m == nil {
		return ""
	}

	if m[1] != "" {
		return m[1]
	}

	return m[2]
}

// routeKind is the registry v2 resource a path addresses.
type routeKind int

const (
	routeBase routeKind = iota + 1
	routeTags
	routeManifest
	routeBlob
	routeUpload
	routeReferrers
)

// route is a parsed registry v2 path: the resource kind, the repository name,
// and the trailing reference (manifest reference, blob digest or upload id).
type route struct {
	kind routeKind
	name string
	ref  string
}

// parseRoute classifies a registry v2 path. Repository names may contain "/",
// so each shape is found by its rightmost marker and the name is everything
// before it. ok is false for any other path, including a name that is not a
// valid ECR repository name, so paths of other /v2 services
// (API Gateway v2 /v2/apis, SES v2 /v2/email) never match.
func parseRoute(path string) (route, bool) {
	if path == v2Root || path == v2Prefix {
		return route{kind: routeBase}, true
	}

	tail, ok := strings.CutPrefix(path, v2Prefix)
	if !ok {
		return route{}, false
	}

	rt, ok := splitRoute(tail)
	if !ok || !repoNamePattern.MatchString(rt.name) {
		return route{}, false
	}

	return rt, true
}

// splitRoute splits the part of a path after /v2/ into a route.
func splitRoute(tail string) (route, bool) {
	if name, ok := strings.CutSuffix(tail, tagsListSuffix); ok {
		return route{kind: routeTags, name: name}, true
	}

	shapes := []struct {
		marker string
		kind   routeKind
		// emptyRef allows an empty trailing segment (POST .../blobs/uploads/).
		emptyRef bool
	}{
		{uploadsMarker, routeUpload, true},
		{referrersMarker, routeReferrers, false},
		{manifestsMarker, routeManifest, false},
		{blobsMarker, routeBlob, false},
	}

	for _, s := range shapes {
		i := strings.LastIndex(tail, s.marker)
		if i <= 0 {
			continue
		}

		ref := tail[i+len(s.marker):]
		if strings.Contains(ref, "/") || (ref == "" && !s.emptyRef) {
			continue
		}

		return route{kind: s.kind, name: tail[:i], ref: ref}, true
	}

	return route{}, false
}

// StarportBucketRegion returns the region named by an ECR presigned layer
// bucket path (/prod-<region>-starport-layer-bucket/...), or "" for any
// other path.
func StarportBucketRegion(path string) string {
	trimmed, ok := strings.CutPrefix(path, "/")
	if !ok {
		return ""
	}

	bucket, _, _ := strings.Cut(trimmed, "/")

	m := starportBucketPattern.FindStringSubmatch(bucket)
	if m == nil {
		return ""
	}

	return m[1]
}

// Matches claims registry v2 requests: a path of one of the shapes above that
// is not another service's request. Real ECR has a host of its own; here every
// AWS service shares one endpoint, and a name the caller chose (an SES
// configuration set, an API Gateway stage, an S3 key) can make another
// service's /v2 path take a registry shape. So a request to an ECR registry
// Host is always claimed, and any other request is declined when
//   - it names a JSON-RPC operation (X-Amz-Target);
//   - it is SigV4-signed for a service other than ecr (docker, crane and oras
//     never sign with SigV4; SDK calls to SES v2 and API Gateway v2 do);
//   - its Host is an S3 virtual-hosted bucket, an execute-api endpoint or a
//     Lambda function URL (<id>.lambda-url.<region>.on.aws), whose paths are
//     the caller's own keys and routes;
//   - its first path segment is the root of another /v2 service (/v2/apis of
//     API Gateway v2, /v2/email of SES v2). A repository whose name starts
//     with one of those segments is reachable through the registry Host
//     <account>.dkr.ecr.<region>.amazonaws.com. (API Gateway v2 /v2/tags/
//     paths carry an ARN, whose ":" no repository name contains, so they
//     never take a registry shape and need no exclusion.)
//
// It also claims path-style requests to ECR's managed starport layer bucket
// (/prod-<region>-starport-layer-bucket/...) when not addressed to a foreign
// virtual host.
func (*DataPlane) Matches(r *http.Request) bool {
	return claimsRequest(r)
}

// Routes declares the registry v2 API, on the registry hosts and on any host
// under /v2, and the ECR layer bucket (Starport) path, whose bucket name no
// template can spell, as a predicate the router tries in declared order.
func (*DataPlane) Routes() []server.Route {
	return []server.Route{
		{
			Service: iamServiceName,
			Match: server.Match{Hosts: []string{
				"*.dkr.ecr.*", "*.dkr.ecr-fips.*", "*.dkr-ecr.*", "*.dkr-ecr-fips.*",
			}},
			Owns: claimsRequest,
		},
		{Service: iamServiceName, Match: server.Match{Template: v2Root + "/**"}, Owns: claimsRequest},
		{Service: iamServiceName, Owns: claimsRequest},
	}
}

// claimsRequest reports whether r is a request this handler serves.
func claimsRequest(r *http.Request) bool {
	if r.Header.Get("X-Amz-Target") != "" {
		return false
	}

	if StarportBucketRegion(r.URL.Path) != "" {
		if isForeignHost(r.Host) {
			return false
		}

		svc := signingService(r)

		return svc == "" || svc == iamServiceName || svc == s3ScopeName
	}

	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		return false
	}

	if RegistryHostRegion(r.Host) != "" {
		return true
	}

	return !foreignRequest(r, rt)
}

// PublicRequest reports whether r is a presigned starport layer download
// request carrying a query-string signature. Under --enforce-auth, clients
// following a 307 redirect strip the registry Authorization header and
// GetDownloadUrlForLayer callers fetch the returned URL directly without AWS
// SigV4 headers; the handler itself validates the cryptographic signature and
// expiry on the URL. Registry /v2/ routes remain protected.
func (d *DataPlane) PublicRequest(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}

	if !d.Matches(r) || StarportBucketRegion(r.URL.Path) == "" {
		return false
	}

	return r.URL.Query().Get("X-Amz-Signature") != ""
}

// foreignRoots are the first path segments other AWS services serve under
// /v2/ on the shared endpoint.
//
//nolint:gochecknoglobals // read-only lookup table.
var foreignRoots = map[string]bool{rootAPIGatewayAPIs: true, rootSESEmail: true}

// First /v2/ path segments of API Gateway v2 and SES v2, and S3 scope name.
const (
	rootAPIGatewayAPIs = "apis"
	rootSESEmail       = "email"
	s3ScopeName        = "s3"
)

// foreignHostPattern matches S3 virtual-hosted (<bucket>.s3.…, <bucket>.s3-…),
// API Gateway execute-api and Lambda function URL hosts: every AWS handler
// that routes on Host. (The API Gateway invocation data planes register ahead
// of the registry; Lambda and S3 register after it.) It is deliberately broader than the S3
// handler's own virtual-host grammar: declining a registry request on such a
// host costs nothing (no registry endpoint has an ".s3" label), while
// importing the S3 handler here would couple two unrelated wire packages.
var foreignHostPattern = regexp.MustCompile(`\.s3[.-]|\.s3$|\.execute-api\.|\.lambda-url\.`)

func isForeignHost(host string) bool {
	lower := strings.ToLower(host)
	if h, _, err := net.SplitHostPort(lower); err == nil {
		lower = h
	}

	return foreignHostPattern.MatchString(lower)
}

// signingService is the service a request is SigV4-signed for: from a full
// signature (header or presigned URL), else from the Authorization header's
// credential scope alone. "" means unsigned.
func signingService(r *http.Request) string {
	if svc := sigv4.Service(r); svc != "" {
		return svc
	}

	return awsquery.CredentialScopeService(r.Header.Get("Authorization"))
}

// foreignRequest reports whether a registry-shaped request on a non-registry
// Host belongs to another service (see Matches).
func foreignRequest(r *http.Request, rt route) bool {
	if svc := signingService(r); svc != "" && svc != iamServiceName {
		return true
	}

	if isForeignHost(r.Host) {
		return true
	}

	first, _, _ := strings.Cut(rt.name, "/")

	return foreignRoots[first]
}

// ServeHTTP dispatches a registry v2 request by resource kind, or serves a
// presigned starport layer download.
func (d *DataPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if StarportBucketRegion(r.URL.Path) != "" {
		d.servePresignedBlob(w, r)
		return
	}

	w.Header().Set(headerAPIVersion, apiVersionValue)

	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		writeOCIError(w, http.StatusNotFound, codeNameUnknown, "unknown registry path", nil)
		return
	}

	switch rt.kind {
	case routeBase:
		d.serveBase(w, r)
	case routeTags:
		d.serveTags(w, r, rt.name)
	case routeManifest:
		d.serveManifest(w, r, rt)
	case routeBlob:
		d.serveBlob(w, r, rt)
	case routeUpload:
		d.serveUpload(w, r, rt)
	case routeReferrers:
		// The referrers API (OCI 1.1) is #1711. A 404 is how the distribution
		// spec says a registry does not support it, and clients then fall back
		// to the referrers tag schema; answering here keeps the path from
		// reaching the S3 fallback.
		writeOCIError(w, http.StatusNotFound, codeUnsupported, "the referrers API is not supported", nil)
	}
}

// serveBase answers the API version check every client sends first.
func (*DataPlane) serveBase(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeUnsupported(w)
		return
	}

	w.Header().Set(headerContentType, contentTypeJSON)
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte("{}"))
	}
}

// digestDetail is the detail of an error about one referenced digest.
type digestDetail struct {
	Digest string `json:"digest"`
}

// tagList is the tags/list response body.
type tagList struct {
	Name string   `json:"name"`
	Tags []string `json:"tags"`
}

// ociError is one entry of the OCI distribution error envelope.
type ociError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  any    `json:"detail,omitempty"`
}

// writeOCIError writes the {"errors":[...]} envelope every registry v2 error
// uses.
func writeOCIError(w http.ResponseWriter, status int, code, msg string, detail any) {
	w.Header().Set(headerAPIVersion, apiVersionValue)
	w.Header().Set(headerContentType, contentTypeJSON)
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(map[string][]ociError{
		"errors": {{Code: code, Message: msg, Detail: detail}},
	})
}

func writeUnsupported(w http.ResponseWriter) {
	writeOCIError(w, http.StatusMethodNotAllowed, codeUnsupported, "The operation is unsupported.", nil)
}

// writeBackendErr maps a provider error to its OCI status and code. The
// provider tags registry errors with ECR exception names; anything else falls
// back to the canonical error code.
func writeBackendErr(w http.ResponseWriter, err error) {
	status, code := ociStatus(err)
	writeOCIError(w, status, code, cerrors.Message(err), nil)
}

// exceptionCodes maps ECR exception names to OCI statuses and codes.
//
//nolint:gochecknoglobals // read-only lookup table.
var exceptionCodes = map[string]struct {
	status int
	code   string
}{
	excRepositoryNotFound: {http.StatusNotFound, codeNameUnknown},
	excImageNotFound:      {http.StatusNotFound, codeManifestUnknown},
	excLayersNotFound:     {http.StatusNotFound, codeBlobUnknown},
	excUploadNotFound:     {http.StatusNotFound, codeBlobUploadUnknown},
	excInvalidLayer:       {http.StatusBadRequest, codeDigestInvalid},
	excDigestMismatch:     {http.StatusBadRequest, codeDigestInvalid},
	excInvalidLayerPart:   {http.StatusRequestedRangeNotSatisfiable, codeBlobUploadInvalid},
}

func ociStatus(err error) (status int, code string) {
	var ex interface{ ECRException() string }
	if stderrors.As(err, &ex) {
		if c, ok := exceptionCodes[ex.ECRException()]; ok {
			return c.status, c.code
		}
	}

	switch {
	case cerrors.IsNotFound(err):
		return http.StatusNotFound, codeNameUnknown
	case cerrors.IsFailedPrecondition(err):
		return http.StatusBadRequest, codeTagInvalid
	case cerrors.IsInvalidArgument(err):
		return http.StatusBadRequest, codeManifestInvalid
	default:
		return http.StatusInternalServerError, codeUnknown
	}
}

// isException reports whether err carries the ECR exception name exc.
func isException(err error, exc string) bool {
	var ex interface{ ECRException() string }

	return stderrors.As(err, &ex) && ex.ECRException() == exc
}

// WriteAuthError renders an authentication failure from the SigV4 gate as the
// OCI 401 docker understands, with the Basic challenge real ECR sends. Under
// --enforce-auth docker's Basic credential is not yet accepted (registry
// requests carry no SigV4 signature), so pushes and pulls fail here with a
// clear "unauthorized" instead of an AWS 403.
func (*DataPlane) WriteAuthError(w http.ResponseWriter, r *http.Request, _ int, _, msg string) {
	if StarportBucketRegion(r.URL.Path) != "" {
		writeS3Error(w, http.StatusForbidden, "AccessDenied", msg)
		return
	}

	w.Header().Set(headerAuthenticate, `Basic realm="https://`+r.Host+`/",service="`+ecrServiceName+`"`)
	writeOCIError(w, http.StatusUnauthorized, codeUnauthorized, msg, nil)
}

// WriteAccessDenied renders an IAM denial in the OCI error shape.
func (*DataPlane) WriteAccessDenied(w http.ResponseWriter, _ *http.Request, msg string) {
	writeOCIError(w, http.StatusForbidden, codeDenied, msg, nil)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*DataPlane) IAMService() string { return iamServiceName }

// OperationName returns the ECR API action a registry v2 request performs, the
// name real ECR logs to CloudTrail for docker traffic and the action IAM
// governs it by. It returns "" for the version check and upload bookkeeping,
// which are not API actions.
func (*DataPlane) OperationName(r *http.Request) string {
	rt, ok := parseRoute(r.URL.Path)
	if !ok {
		return ""
	}

	key := operationKey{kind: rt.kind, method: r.Method}
	if rt.kind == routeUpload && rt.ref == "" {
		key.method = methodStartUpload
	}

	return operationNames[key]
}

// IAM service prefix, and the pseudo-method that keys an upload start (a POST
// to .../blobs/uploads/ with no id) in operationNames.
const (
	iamServiceName    = "ecr"
	methodStartUpload = "start"
)

// ECR actions registry v2 requests perform.
const (
	opListImages                  = "ListImages"
	opBatchGetImage               = "BatchGetImage"
	opPutImage                    = "PutImage"
	opBatchDeleteImage            = "BatchDeleteImage"
	opGetDownloadURLForLayer      = "GetDownloadUrlForLayer"
	opBatchCheckLayerAvailability = "BatchCheckLayerAvailability"
	opInitiateLayerUpload         = "InitiateLayerUpload"
	opUploadLayerPart             = "UploadLayerPart"
	opCompleteLayerUpload         = "CompleteLayerUpload"
)

type operationKey struct {
	kind   routeKind
	method string
}

//nolint:gochecknoglobals // read-only lookup table.
var operationNames = map[operationKey]string{
	{routeTags, http.MethodGet}:        opListImages,
	{routeManifest, http.MethodGet}:    opBatchGetImage,
	{routeManifest, http.MethodHead}:   opBatchGetImage,
	{routeManifest, http.MethodPut}:    opPutImage,
	{routeManifest, http.MethodDelete}: opBatchDeleteImage,
	{routeBlob, http.MethodGet}:        opGetDownloadURLForLayer,
	{routeBlob, http.MethodHead}:       opBatchCheckLayerAvailability,
	{routeUpload, methodStartUpload}:   opInitiateLayerUpload,
	{routeUpload, http.MethodPatch}:    opUploadLayerPart,
	{routeUpload, http.MethodPut}:      opCompleteLayerUpload,
}

// templateRepoCreator is the provider surface that creates a repository from a
// matching repository creation template.
type templateRepoCreator interface {
	CreateRepositoryFromTemplate(ctx context.Context, name, appliedFor string) (*crdriver.Repository, error)
}

// createOnPush creates a repository that does not exist yet when a push reaches
// it and a repository creation template with CREATE_ON_PUSH matches the name. It
// reports false after writing the error when creation fails (for instance a
// template that needs a repository creation role has none): that is a DENIED or
// UNKNOWN registry error carrying the reason, not NAME_UNKNOWN. When no template
// applies it does nothing and the push fails with NAME_UNKNOWN, as on real ECR,
// which does not create a repository with default settings.
func (d *DataPlane) createOnPush(w http.ResponseWriter, r *http.Request, repo string) bool {
	creator, ok := d.reg.(templateRepoCreator)
	if !ok || !repoNamePattern.MatchString(repo) {
		return true
	}

	if _, err := d.reg.GetRepository(r.Context(), repo); err == nil {
		return true
	}

	_, err := creator.CreateRepositoryFromTemplate(r.Context(), repo, "CREATE_ON_PUSH")

	switch {
	case err == nil, isException(err, excRepositoryNotFound):
		return true
	case cerrors.GetCode(err) == cerrors.PermissionDenied:
		writeOCIError(w, http.StatusForbidden, codeDenied, cerrors.Message(err), nil)
	default:
		writeOCIError(w, http.StatusBadRequest, codeUnknown, cerrors.Message(err), nil)
	}

	return false
}
