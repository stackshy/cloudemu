// Package cloudfunctions implements the GCP Cloud Functions v1 REST API as
// a server.Handler. Real cloud.google.com/go/functions/apiv1 clients
// configured with a custom endpoint hit this handler the same way they hit
// cloudfunctions.googleapis.com.
//
// MVP coverage:
//
//	POST   /v1/projects/{p}/locations/{l}/functions             : Create (LRO)
//	GET    /v1/projects/{p}/locations/{l}/functions/{name}      : Get
//	GET    /v1/projects/{p}/locations/{l}/functions             : List
//	DELETE /v1/projects/{p}/locations/{l}/functions/{name}      : Delete (LRO)
//	POST   /v1/projects/{p}/locations/{l}/functions/{name}:call : Synchronous invoke
//	POST   /v1/projects/{p}/locations/{l}/functions/{name}:generateDownloadUrl : Source download URL
//	GET    /v1/operations/{op}                                  : Poll an LRO
//
// All mutating endpoints return Operation envelopes with done=true so SDK
// pollers terminate on the first response.
package cloudfunctions

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cfprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudfunctions"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	pathPrefix      = "/v1/projects/"
	v2PathPrefix    = "/v2/projects/"
	functionsSeg    = "functions"
	locationsSeg    = "locations"
	operationsSeg   = "operations"
	anyLocation     = "-"
	runtimesSeg     = "runtimes"
	contentTypeJSON = "application/json"
	contentTypeZip  = "application/zip"
	maxBodyBytes    = 5 << 20
	// maxUploadBytes bounds a source-zip PUT; real gen1 caps uploads at 100 MiB.
	maxUploadBytes = 100 << 20
	// uploadTokenBytes is the entropy of an upload token.
	uploadTokenBytes = 16
	// frameworkHTTP marks an engine deployment as using the functions-framework
	// request/response contract (GCP Cloud Functions gen1).
	frameworkHTTP = "http"
	// actionUploadSource is the collection action a generated upload URL points
	// back at; the source zip is PUT here.
	actionUploadSource = "uploadSource"
	// actionCall is the synchronous-invoke action.
	actionCall = "call"
	// actionGenerateUploadURL mints an upload URL for a source deploy.
	actionGenerateUploadURL = "generateUploadUrl"
	// actionGenerateDownloadURL mints a URL to download a function's source.
	actionGenerateDownloadURL = "generateDownloadUrl"
	// actionDownloadSource is the action a generated download URL points back at.
	actionDownloadSource = "downloadSource"
	// actionGetIamPolicy / actionSetIamPolicy are the IAM invoker-policy verbs.
	actionGetIamPolicy = "getIamPolicy"
	actionSetIamPolicy = "setIamPolicy"
	// actionTestIamPermissions returns the caller's held permission subset.
	actionTestIamPermissions = "testIamPermissions"
	// gen2OpPrefix namespaces the v2 (gen2) long-running-operation ids this
	// handler mints so its operation polls stay disjoint from Cloud Run's, which
	// also matches /v2/projects/{p}/locations/{l}/operations/... paths.
	gen2OpPrefix = "cf2-"
	// Defaults for a v2 function.
	defaultIngress         = "ALLOW_ALL"
	defaultDockerRegistry  = "ARTIFACT_REGISTRY"
	gen2DefaultMemory      = "256M"
	gen2DefaultCPU         = "0.1666"
	gen2DefaultTimeout     = 60
	gen2DefaultConcurrency = 1
	buildIDBytes           = 8
	mebibyte               = 1 << 20
	triggerSuffixLen       = 6
)

// ObjectStore is the slice of the in-process GCS backend the handler needs to
// fetch a deployment package: a 1st gen sourceArchiveUrl (gs://bucket/object) or
// a 2nd gen storageSource.
type ObjectStore interface {
	GetObject(ctx context.Context, bucket, key string) (*storagedriver.Object, error)
}

// Handler serves GCP Cloud Functions v1 REST requests against a serverless
// driver.
type Handler struct {
	fn sdrv.Serverless
	// uploads stages source zips between generateUploadUrl (which mints a token)
	// and create (which consumes the staged bytes into the function's Code). It
	// is bounded and FIFO-evicting so an abandoned deploy can't grow memory.
	uploads *uploadStaging
	// objects fetches a deployment package from the in-process GCS backend. Nil
	// when no GCS backend is wired; a sourceArchiveUrl deploy then fails loudly
	// rather than silently falling back to the echo stub.
	objects ObjectStore
	// mu guards read-modify-write of docs.
	mu sync.RWMutex
	// run deploys the Cloud Run service behind a gen2 function; nil leaves
	// serviceConfig's service and uri synthesized.
	run RunServices
	// iam stores function IAM policies keyed by canonical resource name (the
	// standard way to grant roles/cloudfunctions.invoker to allUsers).
	iam gcpiam.Store
	// docs holds the resources with no portable-driver representation: gen1
	// metadata and gen2 (v2 API) functions, which are an entirely different
	// shape (buildConfig/serviceConfig/eventTrigger, Cloud Run-backed). The
	// backend keeps them so snapshots carry them.
	docs documentStore
	// ops records every operation this handler mints (gen1 and gen2) so a
	// poll replays it and an unknown name is 404 NOT_FOUND, as real Cloud
	// Functions answers.
	ops *lro.Registry
}

// SetIAMStore wires the shared resource IAM store.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// Option configures a Handler.
type Option func(*Handler)

// WithObjectStore lets a deploy fetch its deployment package from the in-process
// GCS backend so real code runs.
func WithObjectStore(s ObjectStore) Option {
	return func(h *Handler) { h.objects = s }
}

// New returns a Cloud Functions handler backed by fn.
func New(fn sdrv.Serverless, opts ...Option) *Handler {
	h := &Handler{
		fn:      fn,
		uploads: newUploadStaging(),
		iam:     resourceiam.New(),
		ops:     lro.NewRegistry(),
	}

	docs, ok := fn.(documentStore)
	if !ok {
		docs = cfprov.NewDocuments()
	}

	h.docs = docs

	for _, opt := range opts {
		opt(h)
	}

	return h
}

// SetOperationRegistry records this handler's operations in the server-wide
// registry instead of its own.
func (h *Handler) SetOperationRegistry(reg *lro.Registry) { h.ops = reg }

// writeGen1Op mints a completed gen1 operation (operations/{id}) carrying
// response, records it so a later Operations.Get replays it, and writes it.
func (h *Handler) writeGen1Op(w http.ResponseWriter, response map[string]any) {
	name := "operations/" + opmeta.NewID(time.Now())
	h.ops.Register(name, response)

	writeJSON(w, http.StatusOK, operation{Name: name, Done: true, Response: response})
}

// Matches accepts paths that look like Cloud Functions v1: either an LRO poll
// (/v1/operations/...) or a /v1/projects/{p}/locations/{l}/functions[/...]
// path. The locations+functions segment guards us from shadowing Firestore's
// /v1/projects/{p}/databases/... URLs.
func (*Handler) Matches(r *http.Request) bool {
	path := canonicalPath(r.URL.Path)

	if strings.HasPrefix(path, "/v1/operations/") {
		return true
	}

	if strings.HasPrefix(path, v2PathPrefix) {
		return matchesV2(r, path)
	}

	if !strings.HasPrefix(path, pathPrefix) {
		return false
	}

	rest := strings.TrimPrefix(path, pathPrefix)

	// rest is "{project}/locations/{location}/functions[/...]"
	parts := strings.Split(rest, "/")

	const (
		idxScope = 1 // locations
		idxType  = 3 // functions
	)

	if isLocationsList(parts) {
		return matchesLocationsList(r)
	}

	if len(parts) <= idxType {
		return false
	}

	if parts[idxScope] != locationsSeg {
		return false
	}

	// Strip ":action" suffix from the last segment for the type-equality check.
	typePart := parts[idxType]
	if i := strings.Index(typePart, ":"); i >= 0 {
		typePart = typePart[:i]
	}

	return typePart == functionsSeg
}

// canonicalPath maps the preview API versions onto the version whose resource
// shape they share: v2alpha and v2beta (gcloud alpha and beta, terraform
// google-beta) onto v2, and the v1 betas onto v1. Root operation polls stay as
// sent, since other services serve those under their own beta versions.
func canonicalPath(path string) string {
	for _, v := range []string{"/v2alpha/", "/v2beta/"} {
		if rest, ok := strings.CutPrefix(path, v); ok {
			return "/v2/" + rest
		}
	}

	for _, v := range []string{"/v1beta/", "/v1beta1/", "/v1beta2/"} {
		if rest, ok := strings.CutPrefix(path, v+"projects/"); ok {
			return pathPrefix + rest
		}
	}

	return path
}

// ServeHTTP routes requests by URL shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if path := canonicalPath(r.URL.Path); path != r.URL.Path {
		r = r.Clone(r.Context())
		r.URL.Path, r.URL.RawPath = path, ""
	}

	if strings.HasPrefix(r.URL.Path, v2PathPrefix) {
		h.serveV2(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/v1/operations/") {
		h.serveOperation(w, r)
		return
	}

	if rest := strings.Split(strings.TrimPrefix(r.URL.Path, pathPrefix), "/"); isLocationsList(rest) {
		h.listLocations(w, r, rest[0], environmentGen1)
		return
	}

	parts, ok := parseFunctionsPath(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported path")
		return
	}

	if h.serveAction(w, r, parts) {
		return
	}

	if parts.name != "" {
		h.serveResource(w, r, parts)
		return
	}

	h.serveCollection(w, r, parts)
}

// serveAction dispatches the ":action" verbs (call, generateUploadUrl,
// uploadSource, generateDownloadUrl, downloadSource, get/setIamPolicy). It returns true when it
// handled the request; false lets ServeHTTP fall through to the plain resource/collection routes.
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, p functionPath) bool {
	switch p.action {
	case actionCall:
		if p.name == "" {
			return false
		}

		h.serveCall(w, r, p)
	case actionGetIamPolicy, actionSetIamPolicy:
		if p.name == "" {
			return false
		}

		h.serveIamPolicy(w, r, p)
	case actionTestIamPermissions:
		if p.name == "" {
			return false
		}

		h.serveTestIamPermissions(w, r, p)
	case actionGenerateUploadURL:
		h.generateUploadURL(w, r, p)
	case actionUploadSource:
		h.uploadSource(w, r, p.project)
	case actionGenerateDownloadURL:
		h.generateDownloadURL(w, r, p)
	case actionDownloadSource:
		h.downloadSource(w, r, v2Path{project: p.project, location: p.location, name: p.name})
	default:
		return false
	}

	return true
}

func (h *Handler) serveResource(w http.ResponseWriter, r *http.Request, p functionPath) {
	switch r.Method {
	case http.MethodGet:
		h.get(w, r, p)
	case http.MethodPatch:
		h.update(w, r, p)
	case http.MethodDelete:
		h.delete(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *Handler) serveCollection(w http.ResponseWriter, r *http.Request, p functionPath) {
	switch r.Method {
	case http.MethodPost:
		h.create(w, r, p)
	case http.MethodGet:
		h.list(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

// generateUploadURL answers functions:generateUploadUrl, the first step of a
// source-upload deploy. Real Cloud Functions returns a signed GCS URL the
// client PUTs the source zip to; the emulator mints a token, stages a pending
// slot, and returns a URL that points BACK at this same server's
// functions:uploadSource action so the PUT lands here.
func (h *Handler) generateUploadURL(w http.ResponseWriter, r *http.Request, p functionPath) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	token, err := newUploadToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "mint upload token: "+err.Error())
		return
	}

	// Stage a pending (empty) slot so a token is only ever consumed once and an
	// upload against an unknown token is rejected.
	h.uploads.stage(gen1UploadKey(token), nil)

	uploadURL := requestScheme(r) + "://" + r.Host + pathPrefix + p.project + "/" + locationsSeg + "/" + p.location +
		"/" + functionsSeg + ":" + actionUploadSource + "?token=" + token

	writeJSON(w, http.StatusOK, map[string]string{"uploadUrl": uploadURL})
}

// requestScheme returns the URL scheme the request arrived on.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}

// uploadSource accepts the PUT of a source zip to a generated upload URL. The
// bytes of a v2 upload go to the bucket object its storageSource named; those of
// a v1 upload are kept under the URL's token for create to consume. It mirrors
// the signed-URL PUT clients make to GCS: no Authorization, content-type
// application/zip.
func (h *Handler) uploadSource(w http.ResponseWriter, r *http.Request, project string) {
	if r.Method != http.MethodPut {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	token := r.URL.Query().Get("token")

	target := gen2UploadSource(project, token)
	key := target.uploadKey()

	if !h.uploads.has(key) {
		target = nil
		key = gen1UploadKey(token)
	}

	if !h.uploads.has(key) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown or expired upload token")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUploadBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "read upload body: "+err.Error())
		return
	}

	stored, err := h.storeUpload(r.Context(), project, target, body)
	if err != nil {
		writeErr(w, err)
		return
	}

	if !stored {
		h.uploads.stage(key, body)
	}

	// GCS answers a signed-URL PUT with 200 and an empty body.
	w.WriteHeader(http.StatusOK)
}

// consumeUpload pulls the staged source zip named by uploadURL's token into
// cfg.Code and marks the deployment as using the http framework, then removes
// the one-time staging entry. It returns an error when the URL carries no token
// this server minted, or the token resolves to no staged bytes (unknown, already
// consumed, or PUT skipped). This lets create reject it rather than silently
// producing a function that never runs the intended code.
func (h *Handler) consumeUpload(uploadURL string, cfg *sdrv.FunctionConfig) error {
	token := uploadToken(uploadURL)
	if token == "" {
		return errUnresolvedUpload
	}

	code, ok := h.uploads.take(gen1UploadKey(token))
	if !ok || len(code) == 0 {
		return errUnresolvedUpload
	}

	cfg.Code = code
	cfg.Framework = frameworkHTTP

	return nil
}

// loadSource pulls a source deploy's code into cfg from whichever source the
// request names: the staged upload (generateUploadUrl → PUT) or a gs:// archive
// fetched from the in-process GCS backend. It writes the error response and
// returns false on failure so create can bail rather than register a function
// that never runs the intended code.
func (h *Handler) loadSource(w http.ResponseWriter, r *http.Request, body *cloudFunction, cfg *sdrv.FunctionConfig) bool {
	if body.SourceUploadURL != "" {
		if err := h.consumeUpload(body.SourceUploadURL, cfg); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "unknown or already-consumed sourceUploadUrl")
			return false
		}

		return true
	}

	if err := h.consumeArchive(r.Context(), body.SourceArchiveURL, cfg); err != nil {
		writeErr(w, err)
		return false
	}

	return true
}

// consumeArchive fetches the gs://bucket/object source zip named by archiveURL
// from the in-process GCS backend into cfg.Code and marks the deployment as
// using the http framework, the same contract a staged upload uses. A malformed
// URL, an unwired GCS backend, or a missing/empty object is a hard error rather
// than a silently stubbed function.
func (h *Handler) consumeArchive(ctx context.Context, archiveURL string, cfg *sdrv.FunctionConfig) error {
	bucket, object, ok := parseGCSURL(archiveURL)
	if !ok {
		return cerrors.Newf(cerrors.InvalidArgument, "sourceArchiveUrl must be gs://bucket/object, got %q", archiveURL)
	}

	if h.objects == nil {
		return cerrors.New(cerrors.InvalidArgument,
			"sourceArchiveUrl set but no GCS backend is wired; deploy via generateUploadUrl instead")
	}

	obj, err := h.objects.GetObject(ctx, bucket, object)
	if err != nil {
		return err
	}

	if len(obj.Data) == 0 {
		return cerrors.Newf(cerrors.InvalidArgument, "sourceArchiveUrl %q resolves to an empty object", archiveURL)
	}

	cfg.Code = obj.Data
	cfg.Framework = frameworkHTTP

	return nil
}

// parseGCSURL splits a gs://bucket/object URL into its bucket and object name.
func parseGCSURL(raw string) (bucket, object string, ok bool) {
	const scheme = "gs://"

	if !strings.HasPrefix(raw, scheme) {
		return "", "", false
	}

	rest := strings.TrimPrefix(raw, scheme)

	i := strings.Index(rest, "/")
	if i <= 0 || i == len(rest)-1 {
		return "", "", false
	}

	return rest[:i], rest[i+1:], true
}

// uploadToken extracts the ?token= value from a generated upload URL. It returns
// "" when the URL is not one this server minted.
func uploadToken(uploadURL string) string {
	u, err := url.Parse(uploadURL)
	if err != nil {
		return ""
	}

	return u.Query().Get("token")
}

// unsignedURL drops the query of an upload URL, which holds its signature. Real
// Cloud Functions strips the signature of sourceUploadUrl from every function it
// returns.
func unsignedURL(uploadURL string) string {
	unsigned, _, _ := strings.Cut(uploadURL, "?")

	return unsigned
}

// newUploadToken returns a random, single-use upload token.
func newUploadToken() (string, error) {
	b := make([]byte, uploadTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}

	return hex.EncodeToString(b), nil
}

// serveOperation answers GET /v1/operations/{name} with the recorded
// operation, or 404 for a name this handler never minted.
func (h *Handler) serveOperation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	lro.ServeGet(w, h.ops, strings.TrimPrefix(r.URL.Path, "/v1/"))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request, p functionPath) {
	// Real Cloud Functions accepts the function name in either the body or as a
	// "?functionId=" query parameter. SDKs use the body.
	var body cloudFunction
	if !decodeJSON(w, r, &body, msgGen1Function) {
		return
	}

	name, err := h.newFunctionID(r, p.project, p.location, body.Name, environmentGen1)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err = h.validateGen1Create(&body); err != nil {
		writeErr(w, err)
		return
	}

	if err = h.checkGen1Source(&body); err != nil {
		writeErr(w, err)
		return
	}

	h.applyGen1Defaults(&body, p)

	scope := p
	scope.name = name

	cfg := sdrv.FunctionConfig{
		Name:        scope.fullName(),
		Runtime:     body.Runtime,
		Handler:     body.EntryPoint,
		Memory:      int(body.AvailableMemory),
		Tags:        body.Labels,
		Environment: body.EnvVariables,
		Timeout:     timeoutSeconds(body.Timeout),
	}

	// A source deploy carries the code out-of-band. gen1 functions run under the
	// functions-framework request/response contract with a bare entrypoint, which
	// real Cloud Functions requires. Reject a code deploy that omits it.
	if body.SourceUploadURL != "" || body.SourceArchiveURL != "" {
		if body.EntryPoint == "" {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "entryPoint is required")
			return
		}

		if !h.loadSource(w, r, &body, &cfg) {
			return
		}
	}

	info, err := h.fn.CreateFunction(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.putGen1Meta(scope.fullName(), newGen1Meta(&body))

	resource := h.toCloudFunction(info, p)

	h.writeGen1Op(w, resourceAsResponse(resource, "CloudFunction"))
}

// newFunctionID returns the id of the function a create is for, with name the
// one in its body.
func (h *Handler) newFunctionID(r *http.Request, project, location, name, environment string) (string, error) {
	if err := h.functionRules().CheckFunctionLocation(location, environment); err != nil {
		return "", err
	}

	parent := "projects/" + project + "/locations/" + location

	return h.functionRules().FunctionID(parent, name, r.URL.Query().Get("functionId"))
}

// functionRules keeps the GCP rules in force when a wrapper exposes only
// the portable driver. All function operations still go through h.fn.
func (h *Handler) functionRules() sdrv.CloudFunctionRules {
	if rules, ok := h.fn.(sdrv.CloudFunctionRules); ok {
		return rules
	}

	return cfprov.Rules{}
}

// runtimeValidator checks a runtime against the backend's support table,
// generation and clock.
type runtimeValidator interface {
	ValidateRuntimeForEnv(field, runtime, env string) error
}

func (h *Handler) validateRuntimeForEnv(field, runtime, env string) error {
	if v, ok := h.fn.(runtimeValidator); ok {
		return v.ValidateRuntimeForEnv(field, runtime, env)
	}

	return cfprov.ValidateRuntime(field, runtime)
}

// The proto paths of the runtime environment variables of a v1 and a v2 deploy.
const (
	gen1EnvironmentField = "function.environment_variables"
	gen2EnvironmentField = "function.service_config.environment_variables"
)

// checkLabelsAndEnvironment applies the rules for the maps of a deploy.
// environmentField is the proto path of the variables in the request.
func (h *Handler) checkLabelsAndEnvironment(labels map[string]string, environmentField string, variables map[string]string) error {
	if err := h.functionRules().CheckFunctionLabels(labels); err != nil {
		return err
	}

	return h.functionRules().CheckFunctionEnvironment(environmentField, variables)
}

// validateGen1Create applies the v1 create rules before any source is staged
// or fetched.
func (h *Handler) validateGen1Create(body *cloudFunction) error {
	if err := h.validateRuntimeForEnv("function.runtime", body.Runtime, cfprov.EnvironmentGen1); err != nil {
		return err
	}

	if err := h.checkLabelsAndEnvironment(body.Labels, gen1EnvironmentField, body.EnvVariables); err != nil {
		return err
	}

	trigger := cfprov.Gen1Trigger{HTTPS: body.HTTPSTrigger != nil}
	if et := body.EventTrigger; et != nil {
		trigger.Event = &cfprov.EventTrigger{EventType: et.EventType, Resource: et.Resource}
	}

	if err := cfprov.ValidateGen1Trigger(trigger); err != nil {
		return err
	}

	return h.functionRules().CheckGen1Limits(sdrv.Gen1Limits{
		MemoryMB:       int(body.AvailableMemory),
		TimeoutSeconds: timeoutSeconds(body.Timeout),
		MinInstances:   int(body.MinInstances),
		MaxInstances:   int(body.MaxInstances),
	})
}

// validateGen1Update checks any runtime, label, environment variable, limit or masked eventTrigger supplied
// on a v1 PATCH. Partial eventTrigger masks (such as eventTrigger.failurePolicy)
// are merged with the stored trigger so omitted fields are not rejected.
func (h *Handler) validateGen1Update(p functionPath, body *cloudFunction, mask updateMask) error {
	if body.Runtime != "" || mask.names(fieldRuntime) {
		if err := h.validateRuntimeForEnv("function.runtime", body.Runtime, cfprov.EnvironmentGen1); err != nil {
			return err
		}
	}

	if err := h.checkLabelsAndEnvironment(body.Labels, gen1EnvironmentField, body.EnvVariables); err != nil {
		return err
	}

	meta := h.gen1MetaFor(p.fullName(), p.project)

	if err := h.functionRules().CheckGen1Limits(patchedGen1Limits(&meta, body, mask)); err != nil {
		return err
	}

	if !shouldValidateGen1Trigger(body.EventTrigger, mask) {
		return nil
	}

	merged := mergeGen1EventTrigger(meta.eventTrigger, body.EventTrigger, mask)
	if merged == nil {
		return nil
	}

	return cfprov.ValidateGen1Trigger(cfprov.Gen1Trigger{
		Event: &cfprov.EventTrigger{EventType: merged.EventType, Resource: merged.Resource},
	})
}

// applyGen1Defaults translates the defaultable fields of a create or a masked
// patch to the settings the provider uses.
func (h *Handler) applyGen1Defaults(body *cloudFunction, p functionPath) {
	settings := sdrv.Gen1Settings{
		EntryPoint: body.EntryPoint, MemoryMB: int(body.AvailableMemory), TimeoutSeconds: timeoutSeconds(body.Timeout),
		ServiceAccountEmail: body.ServiceAccountEmail, IngressSettings: body.IngressSettings, DockerRegistry: body.DockerRegistry,
	}

	h.functionRules().ApplyGen1Defaults(p.project, p.name, &settings)

	body.EntryPoint = settings.EntryPoint
	body.AvailableMemory = int32Field(settings.MemoryMB)

	if timeoutSeconds(body.Timeout) == 0 {
		body.Timeout = strconv.Itoa(settings.TimeoutSeconds) + "s"
	}

	body.ServiceAccountEmail = settings.ServiceAccountEmail
	body.IngressSettings = settings.IngressSettings
	body.DockerRegistry = settings.DockerRegistry
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, p functionPath) {
	if h.isGen2(p.fullName()) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "function "+p.name+" not found")
		return
	}

	info, err := h.fn.GetFunction(r.Context(), p.fullName())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, h.toCloudFunction(info, p))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request, p functionPath) {
	filter, ok := compileFilter(w, r)
	if !ok {
		return
	}

	infos, err := h.fn.ListFunctions(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	// Sort by id, then by where the function is, so pagination over the base64
	// offset token is stable across calls (the provider store iterates a map in
	// unspecified order).
	slices.SortFunc(infos, func(a, b sdrv.FunctionInfo) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ARN, b.ARN))
	})

	matched := h.gen1Functions(p, infos)
	matched = slices.DeleteFunc(matched, func(cf cloudFunction) bool { return !filter.Match(cf) })

	page, next, err := paginate(len(matched), r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listFunctionsResponse{Functions: matched[page.start:page.end], NextPageToken: next})
}

// gen1Functions renders the functions a v1 list returns: 1st gen only (gen2
// functions share the driver store but are managed through the v2 API), in the
// project and location asked for, where location "-" spans all of them. The ARN
// of a function is its resource name. One created through the Go library has no
// location there: it is listed where a patch recorded it, or else wherever it is
// asked for.
func (h *Handler) gen1Functions(p functionPath, infos []sdrv.FunctionInfo) []cloudFunction {
	gen2, recorded := h.recordedScopes()

	out := make([]cloudFunction, 0, len(infos))

	for i := range infos {
		if gen2[infos[i].ARN] {
			continue
		}

		scopes := recorded[infos[i].Name]
		if scope, ok := parseFunctionsPath("/v1/" + infos[i].ARN); ok {
			scopes = []functionPath{scope}
		} else if len(scopes) == 0 {
			scopes = []functionPath{h.unrecordedScope(p)}
		}

		for _, scope := range scopes {
			if scope.project == p.project && (p.location == anyLocation || scope.location == p.location) {
				out = append(out, h.toCloudFunction(&infos[i], scope))
				break
			}
		}
	}

	return out
}

// recordedScopes returns the resource names of the gen2 functions and, by
// function id, where the gen1 ones have metadata.
func (h *Handler) recordedScopes() (gen2 map[string]bool, gen1 map[string][]functionPath) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	gen2 = map[string]bool{}
	for _, name := range h.gen2Names() {
		gen2[name] = true
	}

	gen1 = map[string][]functionPath{}

	for _, name := range h.gen1Names() {
		if scope, ok := parseFunctionsPath("/v1/" + name); ok {
			gen1[scope.name] = append(gen1[scope.name], scope)
		}
	}

	return gen2, gen1
}

// unrecordedScope places a function with no recorded location in the location
// asked for, or the backend's own for "-".
func (h *Handler) unrecordedScope(p functionPath) functionPath {
	if p.location == anyLocation {
		p.location = "us-central1"
		if backend, ok := h.fn.(locator); ok {
			p.location = backend.DefaultLocation()
		}
	}

	return p
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request, p functionPath) {
	if h.isGen2(p.fullName()) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "function "+p.name+" not found")
		return
	}

	var body cloudFunction
	if !decodeJSON(w, r, &body, msgGen1Function) {
		return
	}

	// A patch may leave the source as it is, but not set two.
	if len(gen1Sources(&body)) > 0 {
		if err := h.checkGen1Source(&body); err != nil {
			writeErr(w, err)
			return
		}
	}

	mask := parseUpdateMask(r.URL.Query())
	h.maskGen1Patch(&body, mask, p)

	if err := h.validateGen1Update(p, &body, mask); err != nil {
		writeErr(w, err)
		return
	}

	cfg := sdrv.FunctionConfig{
		Name:        p.fullName(),
		Runtime:     body.Runtime,
		Handler:     body.EntryPoint,
		Memory:      int(body.AvailableMemory),
		Tags:        body.Labels,
		Environment: body.EnvVariables,
		Timeout:     timeoutSeconds(body.Timeout),
	}

	// A PATCH that carries a new source must redeploy the real code to the engine;
	// resolve it exactly as create does so the new bytes land in cfg.Code and the
	// staged upload token is consumed. A metadata-only PATCH carries no source, so
	// cfg.Code stays empty and the provider leaves the deployed code untouched.
	if body.SourceUploadURL != "" || body.SourceArchiveURL != "" {
		if !h.loadSource(w, r, &body, &cfg) {
			return
		}
	}

	info, err := h.fn.UpdateFunction(r.Context(), p.fullName(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	// A deploy bumps versionId and cuts a fresh build, matching real Cloud
	// Functions, and applies the gen1 metadata carried in the PATCH body under the
	// request's update mask (so a masked field can be cleared).
	h.bumpGen1Meta(p.fullName(), &body, p.project, mask)

	// The archive of the previous source is not the one of a repository source.
	if body.SourceRepository != nil && len(cfg.Code) == 0 {
		h.dropSource(p.fullName())
	}

	resource := h.toCloudFunction(info, p)
	h.writeGen1Op(w, resourceAsResponse(resource, "CloudFunction"))
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, p functionPath) {
	if h.isGen2(p.fullName()) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "function "+p.name+" not found")
		return
	}

	if err := h.fn.DeleteFunction(r.Context(), p.fullName()); err != nil {
		writeErr(w, err)
		return
	}

	key := p.fullName()

	h.mu.Lock()
	h.docs.DeleteDocument(gen1DocPrefix + key)
	h.mu.Unlock()
	h.iam.Delete(key)

	h.writeGen1Op(w, emptyResponse())
}

func (h *Handler) serveCall(w http.ResponseWriter, r *http.Request, p functionPath) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	// The v1 :call invokes gen1 functions only; a gen2 function uses the v2
	// invoke path even though both share the driver store.
	if h.isGen2(p.fullName()) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "function "+p.name+" not found")
		return
	}

	var req callRequest
	if !decodeJSON(w, r, &req, msgCall) {
		return
	}

	out, err := h.fn.Invoke(r.Context(), sdrv.InvokeInput{
		FunctionName: p.fullName(),
		Payload:      []byte(req.Data),
		InvokeType:   "RequestResponse",
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := callResponse{
		ExecutionID: strconv.FormatInt(time.Now().UnixNano(), 10),
	}

	if out.Error != "" {
		resp.Error = out.Error
	} else {
		resp.Result = string(out.Payload)
	}

	writeJSON(w, http.StatusOK, resp)
}

// functionPath holds the components of a Cloud Functions URL.
type functionPath struct {
	project  string
	location string
	name     string
	action   string // "call", etc.
}

// fullName returns the canonical resource name "projects/{p}/locations/{l}/functions/{n}".
func (p functionPath) fullName() string {
	return "projects/" + p.project + "/locations/" + p.location + "/functions/" + p.name
}

// parseFunctionsPath extracts components from a Cloud Functions v1 URL.
//
//	/v1/projects/{p}/locations/{l}/functions
//	/v1/projects/{p}/locations/{l}/functions/{name}
//	/v1/projects/{p}/locations/{l}/functions/{name}:{action}
func parseFunctionsPath(path string) (functionPath, bool) {
	rest := strings.TrimPrefix(path, pathPrefix)

	parts := strings.Split(rest, "/")

	const (
		minParts    = 4 // {project}/locations/{location}/functions
		idxProject  = 0
		idxScope    = 1
		idxLocation = 2
		idxType     = 3
		idxName     = 4
	)

	if len(parts) < minParts || parts[idxScope] != locationsSeg {
		return functionPath{}, false
	}

	typePart := parts[idxType]
	if typePart != functionsSeg {
		// Could be "functions:action" with no name on the collection.
		base, action, hasAction := splitColon(typePart)
		if !hasAction || base != functionsSeg {
			return functionPath{}, false
		}

		return functionPath{
			project: parts[idxProject], location: parts[idxLocation], action: action,
		}, true
	}

	out := functionPath{
		project:  parts[idxProject],
		location: parts[idxLocation],
	}

	if len(parts) > idxName {
		nameWithAction := strings.Join(parts[idxName:], "/")
		if base, action, ok := splitColon(nameWithAction); ok {
			out.name = base
			out.action = action
		} else {
			out.name = nameWithAction
		}
	}

	return out, true
}

func splitColon(s string) (base, action string, ok bool) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return s, "", false
	}

	return s[:i], s[i+1:], true
}

func lastSegment(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}

	return name
}

func (h *Handler) toCloudFunction(info *sdrv.FunctionInfo, p functionPath) cloudFunction {
	scope := p
	scope.name = info.Name

	meta := h.gen1MetaFor(scope.fullName(), p.project)

	cf := cloudFunction{
		Name:                       scope.fullName(),
		Status:                     "ACTIVE",
		Runtime:                    info.Runtime,
		EntryPoint:                 info.Handler,
		AvailableMemory:            int32Field(info.Memory),
		Labels:                     info.Tags,
		EnvVariables:               info.Environment,
		UpdateTime:                 info.LastModified,
		VersionID:                  strconv.FormatInt(meta.versionID, 10),
		ServiceAccountEmail:        meta.serviceAccountEmail,
		IngressSettings:            meta.ingressSettings,
		DockerRegistry:             meta.dockerRegistry,
		BuildID:                    meta.buildID,
		Description:                meta.description,
		SourceArchiveURL:           meta.sourceArchiveURL,
		SourceUploadURL:            unsignedURL(meta.sourceUploadURL),
		SourceRepository:           meta.sourceRepository,
		MaxInstances:               meta.maxInstances,
		MinInstances:               meta.minInstances,
		VPCConnector:               meta.vpcConnector,
		VPCConnectorEgressSettings: meta.vpcConnectorEgressSettings,
	}

	// gen1 functions carry exactly one trigger: an event-driven function created
	// with an eventTrigger echoes it (and NO httpsTrigger); otherwise real Cloud
	// Functions advertises the HTTPS trigger URL clients invoke through.
	if meta.eventTrigger != nil {
		cf.EventTrigger = meta.eventTrigger
	} else {
		cf.HTTPSTrigger = &httpsTrigger{
			URL: "https://" + scope.location + "-" + scope.project + ".cloudfunctions.net/" + scope.name,
		}
	}

	if info.Timeout > 0 {
		cf.Timeout = strconv.Itoa(info.Timeout) + "s"

		// The backend has whole seconds, the metadata the fraction as well.
		if timeoutSeconds(meta.timeout) == info.Timeout {
			cf.Timeout = meta.timeout
		}
	}

	return cf
}

//nolint:gocritic // cf is the response body shape; one copy per LRO response is fine.
func resourceAsResponse(cf cloudFunction, kind string) map[string]any {
	b, err := json.Marshal(cf)
	if err != nil {
		return nil
	}

	out := map[string]any{
		anyTypeKey: "type.googleapis.com/google.cloud.functions.v1." + kind,
	}

	var fields map[string]any
	_ = json.Unmarshal(b, &fields)

	for k, v := range fields {
		out[k] = v
	}

	return out
}

// decodeJSON decodes the request body, a message msg of bodyMessages, into v.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any, msg string) bool {
	raw, ok := readBody(w, r)

	return ok && decodeBody(w, raw, v, msg)
}

// decodeOptionalJSON is decodeJSON for a method whose body may be empty, which
// leaves v as it is.
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, v any, msg string) bool {
	raw, ok := readBody(w, r)

	return ok && (len(raw) == 0 || decodeBody(w, raw, v, msg))
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON: "+err.Error())
		return nil, false
	}

	return raw, true
}

func decodeBody(w http.ResponseWriter, raw []byte, v any, msg string) bool {
	body, err := normalizeBody(raw, msg)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return false
	}

	if err := json.Unmarshal(body, v); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON: "+err.Error())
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
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": msg,
			"status":  reason,
		},
	})
}

func writeErr(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)

	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NOT_FOUND", msg)
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", msg)
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", msg)
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL", msg)
	}
}
