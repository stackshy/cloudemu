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
//	GET    /v1/operations/{op}                                  : Poll an LRO
//
// All mutating endpoints return Operation envelopes with done=true so SDK
// pollers terminate on the first response.
package cloudfunctions

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire"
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
	// actionGenerateDownloadURL mints a URL to download a function's source
	// (gen2 functions.generateDownloadUrl).
	actionGenerateDownloadURL = "generateDownloadUrl"
	// actionDownloadSource is the action a generated download URL points back at.
	actionDownloadSource = "downloadSource"
	// actionGetIamPolicy / actionSetIamPolicy are the IAM invoker-policy verbs.
	actionGetIamPolicy = "getIamPolicy"
	actionSetIamPolicy = "setIamPolicy"
	// actionTestIamPermissions returns the caller's held permission subset.
	actionTestIamPermissions = "testIamPermissions"
)

// ObjectStore is the slice of the in-process GCS backend the handler needs to
// fetch a sourceArchiveUrl (gs://bucket/object) deployment package.
type ObjectStore interface {
	GetObject(ctx context.Context, bucket, key string) (*storagedriver.Object, error)
}

// Handler serves GCP Cloud Functions v1 REST requests against a serverless
// driver.
type Handler struct {
	fn sdrv.Serverless
	// uploads holds source zips between generateUploadUrl and create; nil when
	// the backend has no upload slots.
	uploads sdrv.SourceUploads
	// objects fetches a sourceArchiveUrl (gs://...) deployment package from the
	// in-process GCS backend. Nil when no GCS backend is wired; an archive deploy
	// then fails loudly rather than silently falling back to the echo stub.
	objects ObjectStore
	// iam stores function IAM policies keyed by canonical resource name (the
	// standard way to grant roles/cloudfunctions.invoker to allUsers).
	iam gcpiam.Store
	// gcp is fn's gen2 functions and gen1 metadata, nil when it has none.
	gcp sdrv.GCPFunctions
}

// SetIAMStore wires the shared resource IAM store.
func (h *Handler) SetIAMStore(s gcpiam.Store) { h.iam = s }

// Option configures a Handler.
type Option func(*Handler)

// WithObjectStore lets create() fetch a sourceArchiveUrl (gs://...) deployment
// package from the in-process GCS backend so real code runs.
func WithObjectStore(s ObjectStore) Option {
	return func(h *Handler) { h.objects = s }
}

// New returns a Cloud Functions handler backed by fn.
func New(fn sdrv.Serverless, opts ...Option) *Handler {
	uploads, _ := fn.(sdrv.SourceUploads)
	gcp, _ := fn.(sdrv.GCPFunctions)
	h := &Handler{
		fn:      fn,
		uploads: uploads,
		gcp:     gcp,
	}

	for _, opt := range opts {
		opt(h)
	}

	return h
}

// serviceLabel is the googleapis host label of the API.
const serviceLabel = "cloudfunctions"

// claims accepts /v1/projects/{p}/locations/{l}/functions[/...] paths and
// their v2 counterparts; OperationsHandler serves the operation polls. The
// locations+functions segment guards us from shadowing Firestore's
// /v1/projects/{p}/databases/... URLs.
func (*Handler) claims(r *http.Request) bool {
	path := canonicalPath(r.URL.Path)

	if strings.HasPrefix(path, v2PathPrefix) {
		p, ok := parseV2Path(path)

		return ok && (!p.isLocations || matchesLocationsList(r))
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

// Routes declares the functions and runtimes on every API version and,
// shared, the collection verbs and the locations.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, append(sharedpath.Routes(serviceLabel, h.claims,
		"/{version}/projects/{project}/locations/{location}/"+functionsSeg+"/**",
		"/{version}/projects/{project}/locations/{location}/"+runtimesSeg,
	),
		sharedpath.CollectionVerbs().Choose(serviceLabel, h.claims),
		sharedpath.Locations().Choose(serviceLabel, h.claims),
	))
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
	if h.gcp == nil {
		writeError(w, http.StatusNotImplemented, "UNIMPLEMENTED", "the serverless driver does not serve Cloud Functions")
		return
	}

	if path := canonicalPath(r.URL.Path); path != r.URL.Path {
		r = r.Clone(r.Context())
		r.URL.Path, r.URL.RawPath = path, ""
	}

	if strings.HasPrefix(r.URL.Path, v2PathPrefix) {
		h.serveV2(w, r)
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
// uploadSource, get/setIamPolicy). It returns true when it handled the request;
// false lets ServeHTTP fall through to the plain resource/collection routes.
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
		h.uploadSource(w, r)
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

// loadSource pulls a source deploy's code into cfg from whichever source the
// request names: the staged upload (generateUploadUrl then PUT) or a gs://
// archive fetched from the in-process GCS backend. It writes the error response
// and returns false on failure, so a function is never registered without the
// intended code.
func (h *Handler) loadSource(
	w http.ResponseWriter, r *http.Request, uploadURL, archiveURL string, cfg *sdrv.FunctionConfig,
) bool {
	var err error

	switch {
	case uploadURL != "":
		err = h.consumeUpload(r.Context(), uploadURL, cfg)
	case archiveURL != "":
		err = h.consumeArchive(r.Context(), archiveURL, cfg)
	}

	if err != nil {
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

	cfg.Code, cfg.SourceArchiveURL = obj.Data, archiveURL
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

func (h *Handler) create(w http.ResponseWriter, r *http.Request, p functionPath) {
	// Real Cloud Functions accepts the function name in either the body or as a
	// "?functionId=" query parameter. SDKs use the body.
	var body cloudFunction
	if !decodeJSON(w, r, &body, msgGen1Function) {
		return
	}

	parent := "projects/" + p.project + "/locations/" + p.location

	name, err := h.gcp.NewFunctionID(parent, body.Name, r.URL.Query().Get("functionId"), sdrv.FunctionGen1)
	if err != nil {
		writeErr(w, err)
		return
	}

	p.name = name
	cfg := body.config(p.fullName())

	// Everything is checked before any source is staged or fetched.
	if err = h.gcp.ValidateGen1Function(cfg.Runtime, body.trigger()); err != nil {
		writeErr(w, err)
		return
	}

	if err = h.gcp.ValidateGen1Deployment(cfg, body.metadata(), body.trigger()); err != nil {
		writeErr(w, err)
		return
	}

	// The code of a source deploy comes from the URL, not with the request.
	fromSource := body.SourceUploadURL != "" || body.SourceArchiveURL != ""

	if err = h.gcp.NewGen1Function(r.Context(), &cfg, fromSource); err != nil {
		writeErr(w, err)
		return
	}

	if err = h.gcp.NewGen1Deployment(r.Context(), &cfg); err != nil {
		writeErr(w, err)
		return
	}

	if !h.loadSource(w, r, body.SourceUploadURL, body.SourceArchiveURL, &cfg) {
		return
	}

	info, err := h.fn.CreateFunction(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err = h.gcp.PutGen1Metadata(r.Context(), p.fullName(), body.metadata()); err != nil {
		_ = h.fn.DeleteFunction(r.Context(), p.fullName())

		writeErr(w, err)

		return
	}

	h.writeGen1Op(w, r, info, p)
}

// config is the portable part of a v1 create or patch body.
func (f *cloudFunction) config(name string) sdrv.FunctionConfig {
	return sdrv.FunctionConfig{
		Name:        name,
		Runtime:     f.Runtime,
		Handler:     f.EntryPoint,
		Memory:      int(f.AvailableMemory),
		Tags:        f.Labels,
		Environment: f.EnvVariables,
		Timeout:     timeoutSeconds(f.Timeout),
	}
}

// trigger is the trigger the create body asks for.
func (f *cloudFunction) trigger() sdrv.Gen1Trigger {
	return sdrv.Gen1Trigger{HTTPS: f.HTTPSTrigger != nil, Event: f.metadata().EventTrigger}
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, p functionPath) {
	if !h.checkGen1(w, r, p) {
		return
	}

	info, err := h.fn.GetFunction(r.Context(), p.fullName())
	if err != nil {
		writeErr(w, err)
		return
	}

	cf, err := h.toCloudFunction(r.Context(), info, p)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, cf)
}

// writeGen1Op answers a finished gen1 create or update.
func (h *Handler) writeGen1Op(w http.ResponseWriter, r *http.Request, info *sdrv.FunctionInfo, p functionPath) {
	cf, err := h.toCloudFunction(r.Context(), info, p)
	if err != nil {
		writeErr(w, err)
		return
	}

	response, err := gcprest.TypedAny(cf, gen1FunctionTypeURL)
	writeOp(w, r, response, err)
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

	// Sort by name so pagination over the base64 offset token is stable across
	// calls (the provider store iterates a map in unspecified order).
	// Sort by id, then by where the function is, so pagination over the offset
	// token is stable across calls.
	slices.SortFunc(infos, func(a, b sdrv.FunctionInfo) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ARN, b.ARN))
	})

	matched, err := h.gen1Functions(r.Context(), p, infos)
	if err != nil {
		writeErr(w, err)
		return
	}

	matched = slices.DeleteFunc(matched, func(cf cloudFunction) bool { return !filter.Match(cf) })

	page, next, err := paginate(len(matched), r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listFunctionsResponse{Functions: matched[page.start:page.end], NextPageToken: next})
}

// gen1Functions renders the functions a v1 list returns: 1st gen only (gen2
// functions are managed through the v2 API), in the project and location asked
// for, where location "-" spans all of them. The ARN of a function is its
// resource name. One created through the Go library has no location there: it
// is listed where its metadata records it, or else wherever it is asked for.
func (h *Handler) gen1Functions(ctx context.Context, p functionPath, infos []sdrv.FunctionInfo) ([]cloudFunction, error) {
	gen2, recorded, err := h.recordedMetadata(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]cloudFunction, 0, len(infos))

	for i := range infos {
		if gen2[infos[i].ARN] {
			continue
		}

		var metas []sdrv.Gen1Metadata

		if _, ok := parseFunctionsPath("/v1/" + infos[i].ARN); !ok {
			metas = recorded[infos[i].Name]
		}

		if len(metas) == 0 {
			scope, ok := parseFunctionsPath("/v1/" + infos[i].ARN)
			if !ok {
				scope = h.unrecordedScope(p)
				scope.name = infos[i].Name
			}

			meta, err := h.gcp.Gen1Metadata(ctx, scope.fullName())
			if err != nil {
				return nil, err
			}

			metas = []sdrv.Gen1Metadata{*meta}
		}

		for j := range metas {
			if scope, ok := gen1ScopeIn(p, metas[j].Name); ok {
				out = append(out, cloudFunctionOf(&infos[i], scope, &metas[j]))
				break
			}
		}
	}

	return out, nil
}

// gen1ScopeIn returns the scope of the gen1 function name, and whether a list of
// p shows it.
func gen1ScopeIn(p functionPath, name string) (functionPath, bool) {
	scope, ok := parseFunctionsPath("/v1/" + name)

	return scope, ok && scope.project == p.project && (p.location == anyLocation || scope.location == p.location)
}

// recordedMetadata returns, by function id, which functions are gen2 and the
// metadata of the gen1 ones.
func (h *Handler) recordedMetadata(ctx context.Context) (gen2 map[string]bool, gen1 map[string][]sdrv.Gen1Metadata, err error) {
	fns, err := h.gcp.ListGen2Functions(ctx)
	if err != nil {
		return nil, nil, err
	}

	gen2 = map[string]bool{}
	for i := range fns {
		gen2[fns[i].Name] = true
	}

	metas, err := h.gcp.ListGen1Metadata(ctx)
	if err != nil {
		return nil, nil, err
	}

	gen1 = map[string][]sdrv.Gen1Metadata{}

	for i := range metas {
		id := lastSegment(metas[i].Name)
		gen1[id] = append(gen1[id], metas[i])
	}

	return gen2, gen1, nil
}

// unrecordedScope places a function with no recorded location in the location
// asked for, or the backend's own for "-".
func (h *Handler) unrecordedScope(p functionPath) functionPath {
	if p.location == anyLocation {
		p.location = h.gcp.DefaultLocation()
	}

	return p
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request, p functionPath) {
	if !h.checkGen1(w, r, p) {
		return
	}

	var body cloudFunction
	if !decodeJSON(w, r, &body, msgGen1Function) {
		return
	}

	mask := parseUpdateMask(r.URL.Query())
	cfg := body.config(p.fullName())
	meta := body.metadata()

	// The provider turns the patch into the values to write and checks them
	// before anything is written.
	if err := h.gcp.PrepareGen1Update(r.Context(), p.fullName(), &cfg, &meta, mask); err != nil {
		writeErr(w, err)
		return
	}

	// A PATCH that carries a new source redeploys the real code; a metadata-only
	// one leaves cfg.Code empty and the deployed code untouched.
	if !h.loadSource(w, r, meta.SourceUploadURL, meta.SourceArchiveURL, &cfg) {
		return
	}

	info, err := h.fn.UpdateFunction(r.Context(), p.fullName(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err = h.gcp.BumpGen1Metadata(r.Context(), p.fullName(), meta, mask); err != nil {
		writeErr(w, err)
		return
	}

	h.writeGen1Op(w, r, info, p)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, p functionPath) {
	if !h.checkGen1(w, r, p) {
		return
	}

	if err := h.fn.DeleteFunction(r.Context(), p.fullName()); err != nil {
		writeErr(w, err)
		return
	}

	key := p.fullName()
	gcpiam.DeletePolicies(r.Context(), h.iam, key)

	if err := h.gcp.DeleteGen1Metadata(r.Context(), key); err != nil {
		writeErr(w, err)
		return
	}

	writeOp(w, r, gcprest.EmptyAny(), nil)
}

func (h *Handler) serveCall(w http.ResponseWriter, r *http.Request, p functionPath) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	// The v1 :call invokes gen1 functions only; a gen2 function uses the v2
	// invoke path even though both share the driver store.
	if !h.checkGen1(w, r, p) {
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
		ExecutionID: idgen.FunctionExecutionID(),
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

func parseTimeoutSeconds(t string) int {
	t = strings.TrimSuffix(t, "s")

	n, err := strconv.Atoi(t)
	if err != nil {
		return 0
	}

	return n
}

func (h *Handler) toCloudFunction(ctx context.Context, info *sdrv.FunctionInfo, p functionPath) (cloudFunction, error) {
	p.name = info.Name

	meta, err := h.gcp.Gen1Metadata(ctx, p.fullName())
	if err != nil {
		return cloudFunction{}, err
	}

	return cloudFunctionOf(info, p, meta), nil
}

// cloudFunctionOf renders the v1 resource at scope from the function and its
// metadata.
func cloudFunctionOf(info *sdrv.FunctionInfo, scope functionPath, meta *sdrv.Gen1Metadata) cloudFunction {
	cf := cloudFunction{
		Name:                       scope.fullName(),
		Status:                     "ACTIVE",
		Runtime:                    info.Runtime,
		EntryPoint:                 info.Handler,
		AvailableMemory:            int32Field(info.Memory),
		Labels:                     info.Tags,
		EnvVariables:               info.Environment,
		UpdateTime:                 info.LastModified,
		VersionID:                  strconv.FormatInt(meta.Version, 10),
		ServiceAccountEmail:        meta.ServiceAccountEmail,
		IngressSettings:            meta.IngressSettings,
		DockerRegistry:             meta.DockerRegistry,
		BuildID:                    meta.BuildID,
		Description:                meta.Description,
		SourceArchiveURL:           meta.SourceArchiveURL,
		SourceUploadURL:            unsignedURL(meta.SourceUploadURL),
		SourceRepository:           (*sourceRepository)(meta.SourceRepository),
		MaxInstances:               int32Field(meta.MaxInstances),
		MinInstances:               int32Field(meta.MinInstances),
		VPCConnector:               meta.VPCConnector,
		VPCConnectorEgressSettings: meta.VPCConnectorEgressSettings,
	}

	// gen1 functions carry exactly one trigger: an event-driven function created
	// with an eventTrigger echoes it (and NO httpsTrigger); otherwise real Cloud
	// Functions advertises the HTTPS trigger URL clients invoke through.
	if et := meta.EventTrigger; et != nil {
		cf.EventTrigger = &eventTrigger{EventType: et.EventType, Resource: et.Resource, Service: et.Service}

		if fp := et.FailurePolicy; fp != nil {
			cf.EventTrigger.FailurePolicy = &failurePolicy{}
			if fp.Retry != nil {
				cf.EventTrigger.FailurePolicy.Retry = &fp.Retry
			}
		}
	} else {
		cf.HTTPSTrigger = &httpsTrigger{
			URL: "https://" + scope.location + "-" + scope.project + ".cloudfunctions.net/" + scope.name,
		}
	}

	if info.Timeout > 0 {
		cf.Timeout = strconv.Itoa(info.Timeout) + "s"

		if timeoutSeconds(meta.Timeout) == info.Timeout {
			cf.Timeout = meta.Timeout
		}
	}

	return cf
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
	wire.NoteError(w, reason, msg)
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    status,
			"message": msg,
			"status":  reason,
		},
	})
}

func writeErr(w http.ResponseWriter, err error) {
	e := gcprest.Errors().Resolve(err)
	writeError(w, e.HTTP, e.Status, cerrors.Message(err))
}

// unsignedURL drops the query of an upload URL, which holds its signature. Real
// Cloud Functions strips the signature of sourceUploadUrl from every function it
// returns.
func unsignedURL(uploadURL string) string {
	unsigned, _, _ := strings.Cut(uploadURL, "?")
	return unsigned
}
